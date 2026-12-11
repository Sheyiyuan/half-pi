import { afterEach, describe, expect, it } from "vitest";
import {
  commandPath,
  createFaceWebSDK,
  FaceCommand,
  FaceFeature as F,
  MAX_FACE_SECRET_VALUE_BYTES,
  MIN_FACE_SECRET_VALUE_BYTES,
  validateCommand,
  validateResultData,
  validateServerMessage,
  WEB_OPT_IN_FEATURES,
  type FaceSecretMeta,
  type FaceWebSDK,
} from "../index.js";
import { MockMindTransport, time } from "./mock.js";

const credentials = { serverUrl: "https://mind.example:15707", token: "b".repeat(32) };
function toBase64(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return globalThis.btoa(binary);
}

const meta = { request_id: "req-1" };

const envSecret: FaceSecretMeta = {
  id: "sec_11223344556677889900aabbccddeeff",
  name: "github_token",
  description: "GitHub CLI / API read-write token",
  kind: "env",
  version: 1,
  allowed_hands: [],
  require_confirm: true,
  created_at: time,
  updated_at: time,
};

const fileSecret: FaceSecretMeta = {
  id: "sec_ffeeddccbbaa00998877665544332211",
  name: "deploy-ssh-key",
  description: "Staging SSH deploy key",
  kind: "file",
  version: 2,
  allowed_hands: ["gpu-box", "edge-node"],
  require_confirm: false,
  created_at: time,
  updated_at: "2026-12-08T02:00:00Z",
};

const clients: FaceWebSDK[] = [];
afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
});

function setup(withFeature = true, withScope = true) {
  const transport = new MockMindTransport();
  if (withFeature) transport.capFeatures.push(F.Secrets);
  if (withScope) transport.scopes.push("face:secrets:manage");
  let id = 0;
  const sdk = createFaceWebSDK({
    transport,
    randomId: () => `id-${++id}`,
    commandTimeoutMs: 500,
    chatTimeoutMs: 1500,
    reconnectMinMs: 2,
    reconnectMaxMs: 8,
  });
  clients.push(sdk);
  return { sdk, transport };
}

describe("secrets.v1 protocol validation", () => {
  it("registers feature, command constants, HTTP paths, accepted operations and rate_limited error code", () => {
    expect(F.Secrets).toBe("secrets.v1");
    expect(WEB_OPT_IN_FEATURES).toContain(F.Secrets);
    expect(MIN_FACE_SECRET_VALUE_BYTES).toBe(6);
    expect(MAX_FACE_SECRET_VALUE_BYTES).toBe(1048576);

    expect(FaceCommand.SecretList).toBe("face.secret.list");
    expect(FaceCommand.SecretUpsert).toBe("face.secret.upsert");
    expect(FaceCommand.SecretVerify).toBe("face.secret.verify");
    expect(FaceCommand.SecretDelete).toBe("face.secret.delete");

    expect(commandPath("face.secret.list")).toBe("secret/list");
    expect(commandPath("face.secret.upsert")).toBe("secret/upsert");
    expect(commandPath("face.secret.verify")).toBe("secret/verify");
    expect(commandPath("face.secret.delete")).toBe("secret/delete");

    for (const operation of ["secret.list", "secret.upsert", "secret.verify", "secret.delete"] as const) {
      expect(validateServerMessage("face.accepted", { request_id: "req-1", operation })).toBe(true);
    }
    expect(validateServerMessage("face.accepted", {
      request_id: "req-1",
      operation: "face.secret.list",
    })).toBe(false);

    expect(validateServerMessage("face.error", {
      request_id: "req-1",
      code: "rate_limited",
      message: "too many verification attempts",
      retryable: true,
    })).toBe(true);
  });

  it("validates face:secrets:manage in capabilities.get", () => {
    const transport = new MockMindTransport();
    transport.capFeatures.push(F.Secrets);
    transport.scopes.push("face:secrets:manage");
    expect(validateResultData("capabilities.get", transport.capabilities())).toBe(true);
  });

  it("validates face.secret.list commands and results", () => {
    expect(validateCommand("face.secret.list", meta)).toBe(true);
    expect(validateCommand("face.secret.list", {})).toBe(false);
    expect(validateCommand("face.secret.list", { ...meta, extra: 1 })).toBe(false);

    expect(validateResultData("secret.list", { secrets: [] })).toBe(true);
    expect(validateResultData("secret.list", { secrets: [envSecret, fileSecret] })).toBe(true);

    expect(validateResultData("secret.list", { secrets: null })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [envSecret, { ...fileSecret, id: envSecret.id }],
    })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [envSecret, { ...fileSecret, name: envSecret.name }],
    })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [{ ...envSecret, allowed_hands: null }],
    })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [{ ...envSecret, version: 0 }],
    })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [{ ...envSecret, kind: "http_header" }],
    })).toBe(false);
    expect(validateResultData("secret.list", {
      secrets: [{ ...envSecret, name: "InvalidUpper" }],
    })).toBe(false);
  });

  it("validates face.secret.upsert commands and results", () => {
    const b64SixBytes = toBase64(new Uint8Array([0, 1, 2, 3, 4, 5]));
    const b64FiveBytes = globalThis.btoa("12345");
    const b64Large = toBase64(new Uint8Array(128 * 1024).fill(0x42));

    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      value: "ghp_superSecret123",
    })).toBe(true);

    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "deploy-ssh-key",
      description: "Production SSH private key",
      kind: "file",
      value_base64: b64SixBytes,
      allowed_hands: ["gpu-box"],
      require_confirm: false,
    })).toBe(true);

    // Binary file secrets larger than 64 KiB (up to 1 MiB) are accepted.
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "bundle_cert",
      kind: "file",
      value_base64: b64Large,
    })).toBe(true);

    // Invalid names rejected (must match ^[a-z][a-z0-9_-]{1,63}$).
    for (const badName of ["", "a", "1token", "UPPER_TOKEN", "-bad", "bad.dot", "a" + "b".repeat(64)]) {
      expect(validateCommand("face.secret.upsert", {
        ...meta,
        name: badName,
        kind: "env",
        value: "valid-secret",
      })).toBe(false);
    }

    // Missing value, mutual exclusion, < 6 bytes, invalid base64, > 1 MiB.
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      value: "abcdef",
      value_base64: b64SixBytes,
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      value: "12345",
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "file",
      value_base64: b64FiveBytes,
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "file",
      value_base64: "!!!not-base64!!!",
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      value: "x".repeat(MAX_FACE_SECRET_VALUE_BYTES + 1),
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      description: "bad\u0000desc",
      value: "abcdef",
    })).toBe(false);
    expect(validateCommand("face.secret.upsert", {
      ...meta,
      name: "github_token",
      kind: "env",
      allowed_hands: ["   "],
      value: "abcdef",
    })).toBe(false);

    expect(validateResultData("secret.upsert", { secret: envSecret })).toBe(true);
    expect(validateResultData("secret.upsert", { secret: { ...envSecret, value: "leaked" } })).toBe(false);
  });

  it("validates face.secret.verify and face.secret.delete commands and results", () => {
    const b64 = globalThis.btoa("candidate-bytes");
    expect(validateCommand("face.secret.verify", { ...meta, name: "github_token", candidate: "x" })).toBe(true);
    expect(validateCommand("face.secret.verify", { ...meta, name: "github_token", candidate_base64: b64 })).toBe(true);

    expect(validateCommand("face.secret.verify", { ...meta, name: "github_token" })).toBe(false);
    expect(validateCommand("face.secret.verify", {
      ...meta,
      name: "github_token",
      candidate: "abc",
      candidate_base64: b64,
    })).toBe(false);
    expect(validateCommand("face.secret.verify", {
      ...meta,
      name: "BAD_NAME",
      candidate: "abcdef",
    })).toBe(false);
    expect(validateCommand("face.secret.verify", {
      ...meta,
      name: "github_token",
      candidate_base64: "???",
    })).toBe(false);

    expect(validateResultData("secret.verify", { name: "github_token", matched: true })).toBe(true);
    expect(validateResultData("secret.verify", { name: "github_token", matched: false })).toBe(true);
    expect(validateResultData("secret.verify", { name: "github_token" })).toBe(false);
    expect(validateResultData("secret.verify", { name: "BAD", matched: true })).toBe(false);

    expect(validateCommand("face.secret.delete", { ...meta, name: "github_token" })).toBe(true);
    expect(validateCommand("face.secret.delete", meta)).toBe(false);
    expect(validateCommand("face.secret.delete", { ...meta, name: "BAD" })).toBe(false);

    expect(validateResultData("secret.delete", { name: "github_token", deleted: true })).toBe(true);
    expect(validateResultData("secret.delete", { name: "github_token" })).toBe(false);
  });
});

describe("sdk.secrets Write-Only management actions", () => {
  it("gates list, upsert, verify and delete on secrets.v1 and face:secrets:manage", async () => {
    const missingFeature = setup(false, true);
    await missingFeature.sdk.connect(credentials);
    await expect(missingFeature.sdk.secrets.list()).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(missingFeature.sdk.secrets.upsert({
      name: "github_token",
      kind: "env",
      value: "ghp_secret123",
    })).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(missingFeature.sdk.secrets.verify({
      name: "github_token",
      candidate: "ghp_secret123",
    })).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(missingFeature.sdk.secrets.delete("github_token")).rejects.toMatchObject({ code: "feature_unavailable" });

    const missingScope = setup(true, false);
    await missingScope.sdk.connect(credentials);
    const sentBefore = missingScope.transport.sent.length;
    await expect(missingScope.sdk.secrets.list()).rejects.toMatchObject({ code: "not_permitted" });
    await expect(missingScope.sdk.secrets.upsert({
      name: "github_token",
      kind: "env",
      value: "ghp_secret123",
    })).rejects.toMatchObject({ code: "not_permitted" });
    await expect(missingScope.sdk.secrets.verify({
      name: "github_token",
      candidate: "ghp_secret123",
    })).rejects.toMatchObject({ code: "not_permitted" });
    await expect(missingScope.sdk.secrets.delete("github_token")).rejects.toMatchObject({ code: "not_permitted" });
    expect(missingScope.transport.sent).toHaveLength(sentBefore);
  });

  it("lists, upserts, verifies and deletes secrets while retaining ZERO plaintext or candidates in SDK state", async () => {
    const { sdk, transport } = setup(true, true);
    const rawSecret = "ghp_TopSecretPlaintextValue987654";
    const wrongCandidate = "ghp_WrongCandidateValue123456";

    transport.overrides.set("face.secret.list", call => transport.result(call, {
      secrets: [envSecret, fileSecret],
    }));
    transport.overrides.set("face.secret.upsert", call => {
      expect(call.payload).toMatchObject({
        name: "github_token",
        kind: "env",
        description: "Rotated GitHub token",
        value: rawSecret,
        allowed_hands: ["gpu-box"],
        require_confirm: true,
      });
      transport.result(call, {
        secret: {
          ...envSecret,
          description: "Rotated GitHub token",
          version: 2,
          allowed_hands: ["gpu-box"],
        },
      });
    });
    transport.overrides.set("face.secret.verify", call => {
      transport.result(call, {
        name: String(call.payload.name),
        matched: call.payload.candidate === rawSecret,
      });
    });
    transport.overrides.set("face.secret.delete", call => {
      transport.result(call, { name: String(call.payload.name), deleted: true });
    });

    await sdk.connect(credentials);
    expect(transport.last("face.capabilities.get").payload.accept_features).toContain(F.Secrets);

    const listed = await sdk.secrets.list();
    expect(listed.secrets).toEqual([envSecret, fileSecret]);

    const upserted = await sdk.secrets.upsert({
      name: "github_token",
      kind: "env",
      description: "Rotated GitHub token",
      value: rawSecret,
      allowed_hands: ["gpu-box"],
      require_confirm: true,
    });
    expect(upserted.secret.version).toBe(2);
    expect(upserted.secret.allowed_hands).toEqual(["gpu-box"]);

    const matched = await sdk.secrets.verify({ name: "github_token", candidate: rawSecret });
    expect(matched).toEqual({ name: "github_token", matched: true });

    const unmatched = await sdk.secrets.verify({ name: "github_token", candidate: wrongCandidate });
    expect(unmatched).toEqual({ name: "github_token", matched: false });

    const deleted = await sdk.secrets.delete("github_token");
    expect(deleted).toEqual({ name: "github_token", deleted: true });

    // Security invariant: SDK state and drafts NEVER retain secret values or candidates.
    const serializedState = JSON.stringify(sdk.getState());
    expect(serializedState).not.toContain(rawSecret);
    expect(serializedState).not.toContain(wrongCandidate);
  });

  it("rejects mismatched secret names in server responses and propagates rate_limited errors", async () => {
    const { sdk, transport } = setup(true, true);
    await sdk.connect(credentials);

    transport.overrides.set("face.secret.verify", call => transport.fail(call, "rate_limited"));
    await expect(sdk.secrets.verify({
      name: "github_token",
      candidate: "ghp_candidate",
    })).rejects.toMatchObject({ code: "rate_limited" });

    transport.overrides.set("face.secret.delete", call => transport.result(call, {
      name: "other_secret",
      deleted: true,
    }));
    await expect(sdk.secrets.delete("github_token")).rejects.toMatchObject({ code: "invalid_response" });
  });
});
