#!/usr/bin/env python3
"""Validate or refresh the official model catalog using only the standard library."""

import argparse
import datetime
import difflib
from http.client import HTTPException
import json
import os
from pathlib import Path
import re
import stat
import sys
import tempfile
import unicodedata
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen


ROOT = Path(__file__).resolve().parent.parent
DEFAULT_CATALOG = ROOT / "modules/half-pi-mind/internal/modelregistry/official_catalog.json"
DEFAULT_OVERRIDES = ROOT / "scripts/model_catalog_overrides.json"
DEFAULT_MODELS_DEV_URL = "https://models.dev/api.json"
REQUIRED_PROVIDERS = {"deepseek", "openai", "anthropic", "gemini"}
REASONING_LEVELS = {"none", "low", "medium", "high", "xhigh", "max"}
CATALOG_FIELDS = ("updated_at", "providers", "models")
PROVIDER_FIELDS = ("name", "display_name", "adapter", "base_url", "env_key", "doc_url")
MODEL_FIELDS = (
    "id", "name", "display_name", "provider", "context_window", "max_tokens",
    "context_window_options", "long_context_threshold", "supports_reasoning",
    "reasoning_levels", "default_reasoning_effort", "doc_url",
)
MAX_RESPONSE_BYTES = 32 << 20
MAX_SAFE_INTEGER = (1 << 53) - 1


class CatalogError(Exception):
    """Catalog errors suitable for the command line."""


def valid_label(value):
    if not isinstance(value, str) or not value or value.strip() != value:
        return False
    try:
        return len(value.encode("utf-8")) <= 256 and all(
            unicodedata.category(character) != "Cc" for character in value
        )
    except UnicodeEncodeError:
        return False


def valid_base_url(value):
    if (
        not isinstance(value, str) or not value
        or any(c.isspace() or unicodedata.category(c) in {"Cc", "Cs"} for c in value)
        or len(value.encode("utf-8")) > 2048
        or any(c in value for c in "?#\\")
    ):
        return False
    try:
        parsed = urlsplit(value)
        port = parsed.port
        return (
            parsed.scheme in {"http", "https"} and bool(parsed.hostname)
            and parsed.username is None and (port is None or port > 0)
            and re.search(r'["<>^`{}|]', parsed.hostname) is None
            and re.search(r"%(?![0-9a-fA-F]{2})", value) is None
        )
    except ValueError:
        return False


def is_positive_integer(value):
    return type(value) is int and 0 < value <= MAX_SAFE_INTEGER


def project(record, fields):
    return {field: record[field] for field in fields if field in record}


def unknown_fields(record, fields, path):
    return [f"{path}: unknown key {key!r}" for key in sorted(record.keys() - set(fields))]


def pricing_fields(value, path):
    if isinstance(value, dict):
        for key, item in value.items():
            underscored = re.sub(r"(?<=[a-z0-9])(?=[A-Z])", "_", key)
            words = set(re.split(r"[^a-z0-9]+", underscored.lower()))
            child = f"{path}.{key}"
            if words & {"price", "prices", "pricing", "cost", "costs"}:
                yield f"{child}: pricing and cost keys are forbidden"
            yield from pricing_fields(item, child)
    elif isinstance(value, list):
        for index, item in enumerate(value):
            yield from pricing_fields(item, f"{path}[{index}]")


def validate_catalog(catalog):
    """Return all catalog schema violations found in a parsed JSON value."""
    errors = list(pricing_fields(catalog, "catalog"))
    if not isinstance(catalog, dict):
        return errors + ["catalog: expected a JSON object"]
    errors.extend(unknown_fields(catalog, CATALOG_FIELDS, "catalog"))
    errors.extend(f"catalog: missing key {key!r}" for key in CATALOG_FIELDS if key not in catalog)

    updated_at = catalog.get("updated_at")
    try:
        if not isinstance(updated_at, str) or not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", updated_at):
            raise ValueError
        datetime.date.fromisoformat(updated_at)
    except ValueError:
        errors.append("catalog.updated_at: expected a valid YYYY-MM-DD date")

    providers = catalog.get("providers")
    provider_names = set()
    if not isinstance(providers, list):
        errors.append("catalog.providers: expected an array")
    for index, provider in enumerate(providers if isinstance(providers, list) else ()):
        path = f"catalog.providers[{index}]"
        if not isinstance(provider, dict):
            errors.append(f"{path}: expected an object")
            continue
        errors.extend(unknown_fields(provider, PROVIDER_FIELDS, path))
        name = provider.get("name")
        for field in ("name", "display_name"):
            if not valid_label(provider.get(field)):
                errors.append(f"{path}.{field}: expected a valid label")
        if valid_label(name):
            if name in provider_names:
                errors.append(f"{path}.name: duplicate provider name")
            provider_names.add(name)
        adapter = provider.get("adapter")
        if not isinstance(adapter, str) or adapter not in REQUIRED_PROVIDERS:
            errors.append(f"{path}.adapter: unsupported adapter")
        if not valid_base_url(provider.get("base_url")):
            errors.append(f"{path}.base_url: expected an HTTP(S) URL without userinfo, query or fragment")
        env_key = provider.get("env_key")
        if not valid_label(env_key) or not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", env_key):
            errors.append(f"{path}.env_key: expected an environment variable name")
        if "doc_url" in provider and not isinstance(provider["doc_url"], str):
            errors.append(f"{path}.doc_url: expected a string")
    missing_providers = REQUIRED_PROVIDERS - provider_names
    if missing_providers:
        errors.append(f"catalog.providers: missing required providers {', '.join(sorted(missing_providers))}")

    models = catalog.get("models")
    if not isinstance(models, list) or not models:
        return errors + ["catalog.models: expected a non-empty array"]
    seen_ids = set()
    for index, model in enumerate(models):
        path = f"catalog.models[{index}]"
        if not isinstance(model, dict):
            errors.append(f"{path}: expected an object")
            continue
        errors.extend(unknown_fields(model, MODEL_FIELDS, path))
        for field in ("id", "name", "display_name"):
            if not valid_label(model.get(field)):
                errors.append(f"{path}.{field}: expected a valid label")
        model_id, provider_name = model.get("id"), model.get("provider")
        if valid_label(model_id):
            if model_id in seen_ids:
                errors.append(f"{path}.id: duplicate model ID")
            seen_ids.add(model_id)
        if not valid_label(provider_name) or provider_name not in provider_names:
            errors.append(f"{path}.provider: expected a catalog provider")
        errors.extend(validate_model_metadata(model, path))
    return errors


def validate_model_metadata(model, path):
    errors = []
    context, tokens = model.get("context_window"), model.get("max_tokens")
    for field, value in (("context_window", context), ("max_tokens", tokens)):
        if not is_positive_integer(value):
            errors.append(f"{path}.{field}: expected a positive integer within the JavaScript safe range")
    if is_positive_integer(context) and is_positive_integer(tokens) and tokens > context:
        errors.append(f"{path}.max_tokens: must not exceed context_window")
    options = model.get("context_window_options", [])
    if (
        not isinstance(options, list) or len(options) > 16
        or any(not is_positive_integer(option) for option in options)
        or any(left >= right for left, right in zip(options, options[1:]))
        or (is_positive_integer(context) and any(option > context for option in options))
    ):
        errors.append(f"{path}.context_window_options: expected up to 16 strictly ascending sizes within context_window")
    threshold = model.get("long_context_threshold", 0)
    if (
        type(threshold) is not int or not 0 <= threshold <= MAX_SAFE_INTEGER
        or (is_positive_integer(context) and threshold > context)
    ):
        errors.append(f"{path}.long_context_threshold: expected an integer from 0 to context_window")
    supports = model.get("supports_reasoning")
    if type(supports) is not bool:
        errors.append(f"{path}.supports_reasoning: expected a boolean")
    levels = model.get("reasoning_levels", [])
    if (
        not isinstance(levels, list)
        or any(not isinstance(level, str) or level not in REASONING_LEVELS for level in levels)
        or len(set(levels)) != len(levels) or (levels and supports is not True)
    ):
        errors.append(f"{path}.reasoning_levels: expected unique supported reasoning levels")
    effort = model.get("default_reasoning_effort", "")
    if not isinstance(effort, str) or (
        effort != "" and (
            effort not in REASONING_LEVELS or supports is not True
            or (isinstance(levels, list) and levels and effort not in levels)
        )
    ):
        errors.append(f"{path}.default_reasoning_effort: expected an available reasoning level or an empty string")
    if "doc_url" in model and not isinstance(model["doc_url"], str):
        errors.append(f"{path}.doc_url: expected a string")
    return errors


def enforce_catalog(catalog):
    violations = validate_catalog(catalog)
    if violations:
        raise CatalogError("\n".join(violations))


def reject_non_json_number(_):
    raise ValueError("non-JSON number")


def unique_json_object(pairs):
    obj = {}
    for key, value in pairs:
        if key in obj:
            raise ValueError("duplicate JSON object key")
        obj[key] = value
    return obj


def decode_json(data, source):
    try:
        return json.loads(data, parse_constant=reject_non_json_number, object_pairs_hook=unique_json_object)
    except (ValueError, RecursionError):
        raise CatalogError(f"{source}: invalid JSON") from None


def load_overrides(path):
    raw = decode_json(path.read_text(encoding="utf-8"), "overrides")
    if not isinstance(raw, dict) or set(raw) != {"providers", "models"} or not isinstance(raw["providers"], list):
        raise CatalogError("overrides: expected an object with providers and models")
    providers = []
    for index, provider in enumerate(raw["providers"]):
        entry = f"overrides.providers[{index}]"
        if not isinstance(provider, dict) or not valid_label(provider.get("models_dev_id")):
            raise CatalogError(f"{entry}.models_dev_id: expected a valid label")
        violations = unknown_fields(provider, (*PROVIDER_FIELDS, "models_dev_id"), entry)
        if violations:
            raise CatalogError("\n".join(violations))
        providers.append(project(provider, PROVIDER_FIELDS))
    enforce_catalog({"updated_at": "2000-01-01", "providers": providers, "models": raw["models"]})
    return raw


def fetch_json(url, source, headers=None):
    try:
        request = Request(url, headers={"Accept": "application/json"})
        for name, value in (headers or {}).items():
            request.add_unredirected_header(name, value)
        with urlopen(request, timeout=15) as response:
            data = response.read(MAX_RESPONSE_BYTES + 1)
    except HTTPError as error:
        error.close()
        raise CatalogError(f"{source}: HTTP status {error.code}") from None
    except (HTTPException, OSError, ValueError):
        raise CatalogError(f"{source}: request failed") from None
    if len(data) > MAX_RESPONSE_BYTES:
        raise CatalogError(f"{source}: response exceeded size limit")
    payload = decode_json(data, source)
    if not isinstance(payload, dict):
        raise CatalogError(f"{source}: expected an object")
    return payload


def models_dev_metadata(item):
    if not isinstance(item, dict):
        return {}
    limits = item.get("limit")
    limits = limits if isinstance(limits, dict) else {}
    return {
        "display_name": item.get("name"),
        "context_window": limits.get("context"),
        "max_tokens": limits.get("output"),
        "supports_reasoning": item.get("reasoning"),
    }


def fetch_vendor_models(provider, key):
    adapter = provider["adapter"]
    endpoint = provider["base_url"].rstrip("/")
    if adapter == "anthropic":
        if not endpoint.endswith("/v1"):
            endpoint += "/v1"
        headers = {"x-api-key": key, "anthropic-version": "2023-06-01"}
    elif adapter == "gemini":
        headers = {"x-goog-api-key": key}
    else:
        headers = {"Authorization": f"Bearer {key}"}

    source = provider["name"]
    payload = fetch_json(f"{endpoint}/models", source, headers)
    gemini = adapter == "gemini"
    entries = payload.get("models" if gemini else "data")
    if not isinstance(entries, list):
        raise CatalogError(f"{source}: model list is missing or invalid")
    models = {}
    for item in entries:
        if not isinstance(item, dict):
            continue
        model_id = item.get("name" if gemini else "id")
        if not isinstance(model_id, str):
            continue
        model_id = model_id.strip()
        if gemini:
            methods = item.get("supportedGenerationMethods")
            if not isinstance(methods, list) or "generateContent" not in methods:
                continue
            model_id = model_id.removeprefix("models/")
        if not valid_label(model_id) or key in model_id or model_id in models:
            continue
        metadata = {}
        if gemini:
            metadata = {
                "display_name": item.get("displayName"),
                "context_window": item.get("inputTokenLimit"),
                "max_tokens": item.get("outputTokenLimit"),
                "supports_reasoning": item.get("thinking"),
            }
        elif adapter == "anthropic":
            metadata["display_name"] = item.get("display_name")
        display_name = metadata.get("display_name")
        if isinstance(display_name, str) and key in display_name:
            del metadata["display_name"]
        models[model_id] = metadata
    return models


def merge_metadata(base, live):
    merged = dict(base)
    display = live.get("display_name")
    if isinstance(display, str) and valid_label(display.strip()):
        merged["display_name"] = display.strip()
    reasoning = live.get("supports_reasoning")
    if type(reasoning) is bool and (reasoning or not (base.get("reasoning_levels") or base.get("default_reasoning_effort"))):
        merged["supports_reasoning"] = reasoning

    # Keep curated thresholds and options valid when an upstream window is stale.
    context = live.get("context_window")
    minimum = max([base.get("long_context_threshold", 0), *base.get("context_window_options", [])])
    tokens = live.get("max_tokens")
    if not is_positive_integer(tokens):
        tokens = base.get("max_tokens")
    if is_positive_integer(context) and context >= minimum:
        if is_positive_integer(tokens) and tokens <= context:
            merged["context_window"] = context
        elif is_positive_integer(base.get("max_tokens")) and base["max_tokens"] <= context:
            merged["context_window"] = context
    if is_positive_integer(tokens) and tokens <= merged.get("context_window", 0):
        merged["max_tokens"] = tokens
    return project(merged, MODEL_FIELDS)


def generate_catalog(overrides, previous, source, models_dev_url, updated_at, environment):
    providers = overrides["providers"]
    keys = {provider["name"]: environment.get(provider["env_key"], "").strip() for provider in providers}
    if source == "vendor" and not any(keys.values()):
        variables = ", ".join(provider["env_key"] for provider in providers)
        raise CatalogError(f"vendor source requires an API key. Set one of {variables}")

    use_models_dev = source == "models-dev" or (source == "auto" and not all(keys.values()))
    models_dev = fetch_json(models_dev_url, "models.dev") if use_models_dev else {}
    vendor_models = {
        provider["name"]: fetch_vendor_models(provider, keys[provider["name"]])
        for provider in providers if source != "models-dev" and keys[provider["name"]]
    }
    models_dev_by_provider = {}
    for provider in providers:
        if not use_models_dev or provider["name"] in vendor_models:
            continue
        info = models_dev.get(provider["models_dev_id"], {})
        items = info.get("models", {}) if isinstance(info, dict) else None
        if not isinstance(items, dict):
            raise CatalogError("models.dev: provider model list is invalid")
        models_dev_by_provider[provider["name"]] = items

    existing = {(model["provider"], model["id"]): model for model in previous.get("models", [])}
    published = []
    for curated in overrides["models"]:
        name, model_id = curated["provider"], curated["id"]
        prior = existing.get((name, model_id))
        if name in vendor_models:
            base = merge_metadata(curated, prior or {})
            model = merge_metadata(base, vendor_models[name].get(model_id, {}))
        elif source == "vendor":
            model = prior or curated
        else:
            item = models_dev_by_provider[name].get(model_id)
            model = merge_metadata(curated, models_dev_metadata(item))
        published.append(model)

    seen_ids = {model["id"] for model in published}
    for provider in providers:
        name = provider["name"]
        if name in vendor_models:
            candidates = vendor_models[name]
        elif source == "vendor":
            candidates = {model_id: {} for prior_name, model_id in existing if prior_name == name}
        else:
            continue
        for model_id in sorted(candidates.keys() - seen_ids):
            base = existing.get((name, model_id), {
                "id": model_id, "name": model_id, "display_name": model_id,
                "provider": name, "supports_reasoning": False,
            })
            model = merge_metadata(base, candidates[model_id])
            # Most vendor lists expose IDs only. Publish a new preset once its limits are known.
            if not is_positive_integer(model.get("context_window")) or not is_positive_integer(model.get("max_tokens")):
                continue
            published.append(model)
            seen_ids.add(model_id)

    return {
        "updated_at": updated_at,
        "providers": [project(provider, PROVIDER_FIELDS) for provider in providers],
        "models": published,
    }


def write_catalog(path, data):
    mode = stat.S_IMODE(path.stat().st_mode) if path.exists() else 0o644
    output = tempfile.NamedTemporaryFile(dir=path.parent, delete=False)
    temporary = Path(output.name)
    try:
        with output:
            output.write(data.encode("utf-8"))
        temporary.chmod(mode)
        temporary.replace(path)
    finally:
        temporary.unlink(missing_ok=True)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--catalog", type=Path, default=DEFAULT_CATALOG)
    parser.add_argument("--overrides", type=Path, default=DEFAULT_OVERRIDES)
    parser.add_argument("--check", action="store_true", help="validate the catalog offline")
    parser.add_argument("--source", choices=("auto", "models-dev", "vendor"), default="auto")
    parser.add_argument("--models-dev-url", default=DEFAULT_MODELS_DEV_URL)
    parser.add_argument("--date", default=datetime.date.today().isoformat(), help="catalog date in YYYY-MM-DD format")
    parser.add_argument("--dry-run", action="store_true", help="print a diff without writing the catalog")
    args = parser.parse_args(argv)

    try:
        current = args.catalog.read_bytes().decode("utf-8") if args.check or args.catalog.exists() else ""
        if args.check:
            catalog = decode_json(current, "catalog")
            enforce_catalog(catalog)
            print(f"Catalog OK ({len(catalog['providers'])} providers, {len(catalog['models'])} models)")
            return 0

        overrides = load_overrides(args.overrides)
        previous = {}
        if current and args.source != "models-dev":
            previous = decode_json(current, "catalog")
            enforce_catalog(previous)
        catalog = generate_catalog(overrides, previous, args.source, args.models_dev_url, args.date, os.environ)
        enforce_catalog(catalog)
        updated = json.dumps(catalog, ensure_ascii=False, indent=2) + "\n"
        if args.dry_run:
            diff = difflib.unified_diff(
                current.splitlines(keepends=True), updated.splitlines(keepends=True),
                fromfile=f"{args.catalog} (current)", tofile=f"{args.catalog} (updated)",
            )
            text = "".join(line if line.endswith("\n") else line + "\n\\ No newline at end of file\n" for line in diff)
            if text:
                print(text, end="")
            else:
                print("No changes")
        elif updated == current:
            print("No changes")
        else:
            write_catalog(args.catalog, updated)
            print(f"Updated {args.catalog} ({len(catalog['models'])} models)")
        return 0
    except (CatalogError, OSError, UnicodeError) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
