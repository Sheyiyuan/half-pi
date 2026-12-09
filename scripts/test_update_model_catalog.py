"""Offline tests for catalog validation and source merging."""

from contextlib import redirect_stderr, redirect_stdout
from copy import deepcopy
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from urllib.error import HTTPError

import update_model_catalog as updater


class UpdateModelCatalogTests(unittest.TestCase):
    def setUp(self):
        self.catalog = json.loads(updater.DEFAULT_CATALOG.read_bytes())
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.target = Path(temporary.name) / "catalog.json"

    def run_cli(self, *args):
        stdout, stderr = io.StringIO(), io.StringIO()
        with redirect_stdout(stdout), redirect_stderr(stderr):
            status = updater.main(args)
        return status, stdout.getvalue(), stderr.getvalue()

    def write_catalog(self, catalog):
        self.target.write_text(json.dumps(catalog), encoding="utf-8")

    def test_check_current_catalog_is_offline(self):
        with patch.object(updater, "urlopen") as request:
            status, stdout, stderr = self.run_cli(
                "--check", "--overrides", str(self.target), "--models-dev-url", "http://localhost:1",
            )
        self.assertEqual((status, stderr), (0, ""))
        self.assertIn("Catalog OK (4 providers, 17 models)", stdout)
        request.assert_not_called()

    def test_check_invariants(self):
        cases = (
            ("catalog", "extra", [], "unknown key"),
            ("catalog", "updated_at", "2026-02-29", "YYYY-MM-DD"),
            ("catalog", "updated_at", "2026-1-01", "YYYY-MM-DD"),
            ("catalog", "providers", [], "missing required providers"),
            ("catalog", "models", [], "non-empty array"),
            ("provider", "name", " leading", "valid label"),
            ("provider", "name", "openai", "duplicate provider name"),
            ("provider", "display_name", "", "valid label"),
            ("provider", "adapter", "scripted", "unsupported adapter"),
            ("provider", "base_url", "https://user:pass@example.com/v1", "without userinfo"),
            ("provider", "base_url", "https://example.com/v1?", "without userinfo"),
            ("provider", "base_url", "https://example.com/v1#", "without userinfo"),
            ("provider", "base_url", "ftp://example.com/v1", "HTTP(S)"),
            ("provider", "base_url", "https://example|invalid.test/v1", "HTTP(S)"),
            ("provider", "base_url", "https://example.test/" + "模" * 700, "HTTP(S)"),
            ("provider", "env_key", "LLM DEEPSEEK API KEY", "environment variable name"),
            ("provider", "env", "unused", "unknown key"),
            ("model", "id", "deepseek-v4-pro", "duplicate model ID"),
            ("model", "name", "x\u0085y", "valid label"),
            ("model", "display_name", "模" * 86, "valid label"),
            ("model", "provider", "unknown", "expected a catalog provider"),
            ("model", "context_window", -1, "positive integer"),
            ("model", "context_window", 1 << 63, "JavaScript safe range"),
            ("model", "max_tokens", 0, "positive integer"),
            ("model", "max_tokens", True, "positive integer"),
            ("model", "max_tokens", 1 << 53, "JavaScript safe range"),
            ("model", "max_tokens", 1000001, "must not exceed"),
            ("model", "context_window_options", None, "strictly ascending"),
            ("model", "context_window_options", [1, 3, 2], "strictly ascending"),
            ("model", "context_window_options", [1, 1], "strictly ascending"),
            ("model", "context_window_options", list(range(1, 18)), "up to 16"),
            ("model", "context_window_options", [0], "strictly ascending"),
            ("model", "context_window_options", [1000001], "within context_window"),
            ("model", "long_context_threshold", -1, "expected an integer"),
            ("model", "long_context_threshold", 1000001, "expected an integer"),
            ("model", "supports_reasoning", "true", "expected a boolean"),
            ("model", "supports_reasoning", False, "unique supported reasoning levels"),
            ("model", "reasoning_levels", ["extra"], "unique supported reasoning levels"),
            ("model", "reasoning_levels", ["high", "high"], "unique supported reasoning levels"),
            ("model", "reasoning_levels", None, "unique supported reasoning levels"),
            ("model", "default_reasoning_effort", "extra", "available reasoning level"),
            ("model", "default_reasoning_effort", "medium", "available reasoning level"),
            ("model", "default_reasoning_effort", None, "available reasoning level"),
            ("model", "doc_url", None, "expected a string"),
            ("model", "extra", 0, "unknown key"),
        )
        for location, key, value, message in cases:
            with self.subTest(location=location, key=key, value=value):
                bad = deepcopy(self.catalog)
                target = {"catalog": bad, "provider": bad["providers"][0], "model": bad["models"][0]}[location]
                target[key] = value
                self.write_catalog(bad)
                status, stdout, stderr = self.run_cli("--check", "--catalog", str(self.target))
                self.assertEqual((status, stdout), (1, ""))
                self.assertIn(message, stderr)

    def test_check_reports_recursive_pricing_fields_and_other_errors(self):
        bad = deepcopy(self.catalog)
        prices = ("price", "pricing", "cost", "input_cost", "output_cost", "input_price", "output_price",
                  "cache_read_cost", "cache_write_cost", "cachedInputPrice")
        bad["models"][0]["metadata"] = [{key: 1} for key in prices]
        del bad["updated_at"]
        bad["models"][0]["max_tokens"] = 0
        self.write_catalog(bad)
        status, _, stderr = self.run_cli("--check", "--catalog", str(self.target))
        self.assertEqual(status, 1)
        for key in prices:
            self.assertIn(f".{key}: pricing and cost keys are forbidden", stderr)
        self.assertIn("missing key 'updated_at'", stderr)
        self.assertIn("unknown key 'metadata'", stderr)
        self.assertIn("max_tokens: expected a positive integer", stderr)

    def test_check_invalid_json_structure(self):
        for contents in ("[1, 2]", '{"updated_at": null, "updated_at": false}', '{"updated_at": NaN}', "{"):
            with self.subTest(contents=contents):
                self.target.write_text(contents, encoding="utf-8")
                status, _, stderr = self.run_cli("--check", "--catalog", str(self.target))
                self.assertEqual(status, 1)
                self.assertTrue("invalid JSON" in stderr or "expected a JSON object" in stderr)

    def test_models_dev_merge(self):
        upstream = {
            "deepseek": {"models": {
                "deepseek-flash": {
                    "name": "DeepSeek 实时 Flash", "reasoning": False,
                    "limit": {"context": 1200000, "output": 350000},
                    "cost": {"input": 1, "output": 2},
                },
                "deepseek-v4-pro": {
                    "name": "DeepSeek Pro", "reasoning": True,
                    "limit": {"context": 750000, "output": 150000},
                },
                "uncurated": {"name": "Uncurated", "limit": {"context": 10, "output": 2}},
            }},
            "google": {"models": {
                "gemini-2.5-flash": {
                    "name": "Gemini Live", "reasoning": True,
                    "limit": {"context": 1200000, "output": 50000},
                },
            }},
        }
        url = "http://test.invalid/api.json"
        arguments = ("--catalog", str(self.target), "--source", "models-dev", "--date", "2027-01-02", "--models-dev-url", url)
        with patch.object(updater, "urlopen", side_effect=lambda *_args, **_kwargs: self.response(upstream)) as request:
            status, _, stderr = self.run_cli(*arguments)
            self.assertEqual((status, stderr), (0, ""))
            original = self.target.read_bytes()
            self.assertEqual(self.run_cli(*arguments), (0, "No changes\n", ""))
            self.assertEqual(self.target.read_bytes(), original)
        self.assertEqual([call.args[0].full_url for call in request.call_args_list], [url, url])
        result = self.read_output()
        self.assertEqual(result["updated_at"], "2027-01-02")
        self.assertEqual([model["id"] for model in result["models"]], [model["id"] for model in self.catalog["models"]])
        models = {model["id"]: model for model in result["models"]}
        flash = models["deepseek-flash"]
        self.assertEqual((flash["display_name"], flash["context_window"], flash["max_tokens"]),
                         ("DeepSeek 实时 Flash", 1200000, 350000))
        self.assertIn("DeepSeek 实时 Flash".encode(), original)
        self.assertTrue(flash["supports_reasoning"])
        self.assertEqual(flash["context_window_options"], self.catalog["models"][0]["context_window_options"])
        self.assertEqual(models["deepseek-v4-pro"]["context_window"], 1000000)
        self.assertEqual(models["gemini-2.5-flash"]["max_tokens"], 50000)
        self.assertEqual(models["gpt-6.2-astra"], self.catalog["models"][2])

    def test_vendor_merge(self):
        previous = deepcopy(self.catalog)
        previous["models"][0]["display_name"] = "Prior DeepSeek Flash"
        previous["models"][2]["display_name"] = "Prior GPT-6.2 Astra"
        previous["models"].extend([
            dict(previous["models"][2], id="openai-custom", name="openai-custom"),
            dict(previous["models"][2], id="openai-removed", name="openai-removed"),
            dict(previous["models"][0], id="deepseek-custom", name="deepseek-custom"),
        ])
        self.write_catalog(previous)
        secrets = {
            "LLM_OPENAI_API_KEY": "private-openai",
            "LLM_ANTHROPIC_API_KEY": "private-anthropic",
            "LLM_GEMINI_API_KEY": "private-gemini",
        }
        responses = {
            "https://api.openai.com/v1/models": {"data": [
                {"id": "gpt-6.2-astra"}, {"id": "openai-custom"}, {"id": "openai-unlisted"},
            ]},
            "https://api.anthropic.com/v1/models": {"data": [
                {"id": "claude-opus-5-5", "display_name": "Claude Live"},
            ]},
            "https://generativelanguage.googleapis.com/v1beta/models": {"models": [
                {"name": "models/gemini-4-carbon", "displayName": "Gemini Carbon Live", "inputTokenLimit": 1200000,
                 "outputTokenLimit": 120000, "thinking": True, "supportedGenerationMethods": ["generateContent"]},
                {"name": "models/gemini-live", "displayName": "Gemini Live", "inputTokenLimit": 10000,
                 "outputTokenLimit": 1000, "thinking": True, "supportedGenerationMethods": ["generateContent"],
                 "pricing": {"cost": 42}},
                {"name": "models/gemini-embedding", "inputTokenLimit": 10000, "outputTokenLimit": 1000,
                 "supportedGenerationMethods": ["embedContent"]},
                {"name": "models/echo-private-gemini", "inputTokenLimit": 10000, "outputTokenLimit": 1000,
                 "supportedGenerationMethods": ["generateContent"]},
                {"name": "models/gemini-echo-display", "displayName": "echo private-gemini", "inputTokenLimit": 10000,
                 "outputTokenLimit": 1000, "supportedGenerationMethods": ["generateContent"]},
            ]},
        }

        def serve(request, timeout):
            self.assertGreater(timeout, 0)
            if request.full_url.startswith("https://api.openai.com"):
                self.assertEqual(request.get_header("Authorization"), "Bearer private-openai")
            elif request.full_url.startswith("https://api.anthropic.com"):
                self.assertEqual(request.get_header("X-api-key"), "private-anthropic")
                self.assertEqual(request.get_header("Anthropic-version"), "2023-06-01")
            elif request.full_url.startswith("https://generativelanguage.googleapis.com"):
                self.assertEqual(request.get_header("X-goog-api-key"), "private-gemini")
            return self.response(responses[request.full_url])

        arguments = ("--catalog", str(self.target), "--source", "vendor", "--date", "2027-01-02")
        with patch.dict(os.environ, secrets, clear=True), patch.object(updater, "urlopen", side_effect=serve) as request:
            status, stdout, stderr = self.run_cli(*arguments)
            self.assertEqual((status, stderr), (0, ""))
            self.assertEqual([call.args[0].full_url for call in request.call_args_list], list(responses))
            self.assertEqual(self.run_cli(*arguments), (0, "No changes\n", ""))

        result = self.read_output()
        models = {model["id"]: model for model in result["models"]}
        self.assertEqual(models["deepseek-flash"]["display_name"], "Prior DeepSeek Flash")
        self.assertIn("deepseek-custom", models)
        self.assertIn("openai-custom", models)
        self.assertEqual(models["gpt-6.2-astra"]["display_name"], "Prior GPT-6.2 Astra")
        self.assertNotIn("openai-removed", models)
        self.assertNotIn("openai-unlisted", models)
        self.assertIn("claude-sonnet-5-5", models)
        self.assertEqual(models["claude-opus-5-5"]["display_name"], "Claude Live")
        self.assertEqual(models["gemini-4-carbon"]["max_tokens"], 120000)
        self.assertEqual(models["gemini-live"]["context_window"], 10000)
        self.assertTrue(models["gemini-live"]["supports_reasoning"])
        self.assertNotIn("gemini-embedding", models)
        self.assertNotIn("echo-private-gemini", models)
        self.assertEqual(models["gemini-echo-display"]["display_name"], "gemini-echo-display")
        for secret in secrets.values():
            self.assertNotIn(secret, stdout + stderr + self.target.read_text(encoding="utf-8"))

    def test_auto_uses_each_providers_available_source(self):
        payloads = {
            updater.DEFAULT_MODELS_DEV_URL: {
                "openai": {"models": "irrelevant when vendor is available"},
                "google": {"models": {"gemini-2.5-flash": {"name": "Gemini From Models.dev"}}},
            },
            "https://api.openai.com/v1/models": {"data": [{"id": "gpt-6.2-astra"}]},
        }
        with patch.dict(os.environ, {"LLM_OPENAI_API_KEY": "private-openai"}, clear=True), patch.object(
            updater, "urlopen", side_effect=lambda request, **_: self.response(payloads[request.full_url])
        ) as request:
            status, _, stderr = self.run_cli("--catalog", str(self.target), "--source", "auto", "--date", "2027-01-02")
        self.assertEqual((status, stderr), (0, ""))
        self.assertEqual([call.args[0].full_url for call in request.call_args_list], list(payloads))
        models = {model["id"]: model for model in self.read_output()["models"]}
        self.assertEqual(models["gpt-6.2-astra"]["display_name"], "GPT-6.2 Astra")
        self.assertEqual(models["gemini-2.5-flash"]["display_name"], "Gemini From Models.dev")

    def test_vendor_requires_credentials_and_keeps_http_errors_private(self):
        arguments = ("--catalog", str(self.target), "--source", "vendor")
        with patch.dict(os.environ, {}, clear=True), patch.object(updater, "urlopen") as request:
            status, _, stderr = self.run_cli(*arguments)
        self.assertEqual(status, 1)
        for provider in self.catalog["providers"]:
            self.assertIn(provider["env_key"], stderr)
        request.assert_not_called()

        error = HTTPError("https://example.test", 401, "private secret", {}, io.BytesIO(b"unexpected upstream body"))
        with patch.dict(os.environ, {"LLM_OPENAI_API_KEY": "private secret"}, clear=True), patch.object(
            updater, "urlopen", side_effect=error,
        ):
            status, stdout, stderr = self.run_cli(*arguments)
        self.assertEqual((status, stdout, stderr), (1, "", "openai: HTTP status 401\n"))
        self.assertFalse(self.target.exists())

    def test_dry_run_leaves_catalog_unchanged(self):
        original = updater.DEFAULT_CATALOG.read_bytes()
        self.target.write_bytes(original)
        arguments = ("--catalog", str(self.target), "--source", "models-dev", "--dry-run")
        with patch.object(updater, "urlopen", side_effect=lambda *_args, **_kwargs: self.response({})):
            status, stdout, stderr = self.run_cli(*arguments, "--date", "2027-01-02")
            self.assertEqual((status, stderr), (0, ""))
            self.assertIn('+  "updated_at"', stdout)
            self.assertIn('"2027-01-02"', stdout)
            self.assertEqual(self.run_cli(*arguments, "--date", self.catalog["updated_at"]), (0, "No changes\n", ""))
        self.assertEqual(self.target.read_bytes(), original)

    def read_output(self):
        output = self.target.read_bytes()
        self.assertTrue(output.endswith(b"\n"))
        catalog = json.loads(output)
        self.assertEqual(updater.validate_catalog(catalog), [])
        self.assertEqual(output.decode(), json.dumps(catalog, ensure_ascii=False, indent=2) + "\n")
        return catalog

    @staticmethod
    def response(payload):
        return io.BytesIO(json.dumps(payload).encode())


if __name__ == "__main__":
    unittest.main()
