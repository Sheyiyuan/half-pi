import { afterEach, describe, expect, it } from "vitest";
import {
  commandPath,
  createFaceWebSDK,
  FaceCommand,
  FaceFeature as F,
  validateCommand,
  validateResultData,
  validateServerMessage,
  WEB_OPT_IN_FEATURES,
  type FaceHandAddResult,
  type FaceHandCredentialSummary,
  type FaceWebSDK,
} from "../index.js";
import { MockMindTransport, time } from "./mock.js";

const credentials = { serverUrl: "https://mind.example:15707", token: "b".repeat(32) };
const meta = { request_id: "req-1" };
const handUrl = "grpcs://127.0.0.1:15708";
const token = "a".repeat(32);
const applicationKey = "c".repeat(32);

const onlineCred: FaceHandCredentialSummary = {
  id: 1,
  label: "gpu-box",
  created_at: time,
  connected: true,
};

const offlineCred: FaceHandCredentialSummary = {
  id: 2,
  label: "mac-studio",
  created_at: time,
  connected: false,
};

const addedResult: FaceHandAddResult = {
  id: 3,
  label: "edge-node",
  token,
  application_key: applicationKey,
  created_at: time,
  hand_url: handUrl,
};

const clients: FaceWebSDK[] = [];
afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
});

function setup(withFeature = true, withScope = true) {
  const transport = new MockMindTransport();
  if (withFeature) transport.capFeatures.push(F.HandsManage);
  if (withScope) transport.scopes.push("face:hands:manage");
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

describe("hands_manage.v1 protocol validation", () => {
  it("registers feature, command constants, HTTP paths and accepted operations", () => {
    expect(F.HandsManage).toBe("hands_manage.v1");
    expect(WEB_OPT_IN_FEATURES).toContain(F.HandsManage);
    expect(FaceCommand.HandCredentialList).toBe("face.hand.credentials.list");
    expect(FaceCommand.HandAdd).toBe("face.hand.add");
    expect(FaceCommand.HandRemove).toBe("face.hand.remove");

    expect(commandPath("face.hand.credentials.list")).toBe("hand/credentials/list");
    expect(commandPath("face.hand.add")).toBe("hand/add");
    expect(commandPath("face.hand.remove")).toBe("hand/remove");

    for (const operation of ["hand.credentials.list", "hand.add", "hand.remove"] as const) {
      expect(validateServerMessage("face.accepted", { request_id: "req-1", operation })).toBe(true);
    }
    expect(validateServerMessage("face.accepted", {
      request_id: "req-1",
      operation: "face.hand.credentials.list",
    })).toBe(false);
  });

  it("validates face:hands:manage in capabilities.get", () => {
    const transport = new MockMindTransport();
    transport.capFeatures.push(F.HandsManage);
    transport.scopes.push("face:hands:manage");
    expect(validateResultData("capabilities.get", transport.capabilities())).toBe(true);
  });

  it("validates face.hand.credentials.list commands and results", () => {
    expect(validateCommand("face.hand.credentials.list", meta)).toBe(true);
    expect(validateCommand("face.hand.credentials.list", {})).toBe(false);
    expect(validateCommand("face.hand.credentials.list", { ...meta, extra: 1 })).toBe(false);

    expect(validateResultData("hand.credentials.list", { credentials: [] })).toBe(true);
    expect(validateResultData("hand.credentials.list", {
      credentials: [onlineCred, offlineCred],
      hand_url: handUrl,
    })).toBe(true);

    expect(validateResultData("hand.credentials.list", { credentials: null })).toBe(false);
    expect(validateResultData("hand.credentials.list", {
      credentials: [onlineCred, { ...offlineCred, id: onlineCred.id }],
    })).toBe(false);
    expect(validateResultData("hand.credentials.list", {
      credentials: [{ ...onlineCred, id: 0 }],
    })).toBe(false);
    expect(validateResultData("hand.credentials.list", {
      credentials: [{ ...onlineCred, label: "   " }],
    })).toBe(false);
    expect(validateResultData("hand.credentials.list", {
      credentials: [{ ...onlineCred, label: "bad\u0000label" }],
    })).toBe(false);
    expect(validateResultData("hand.credentials.list", {
      credentials: [{ ...onlineCred, created_at: "0001-01-01T00:00:00Z" }],
    })).toBe(false);
  });

  it("validates face.hand.add commands and one-time credential results", () => {
    expect(validateCommand("face.hand.add", { ...meta, label: "gpu-box" })).toBe(true);
    for (const badLabel of ["", "   ", "\u2003", "bad\u001flabel", "界".repeat(86)]) {
      expect(validateCommand("face.hand.add", { ...meta, label: badLabel })).toBe(false);
    }

    expect(validateResultData("hand.add", addedResult)).toBe(true);
    const { hand_url: _omitted, ...withoutUrl } = addedResult;
    expect(validateResultData("hand.add", withoutUrl)).toBe(true);

    expect(validateResultData("hand.add", { ...addedResult, id: 0 })).toBe(false);
    expect(validateResultData("hand.add", { ...addedResult, token: "" })).toBe(false);
    expect(validateResultData("hand.add", { ...addedResult, application_key: "" })).toBe(false);
    expect(validateResultData("hand.add", { ...addedResult, label: "  " })).toBe(false);
    expect(validateResultData("hand.add", { ...addedResult, extra: true })).toBe(false);
  });

  it("validates face.hand.remove commands and results", () => {
    expect(validateCommand("face.hand.remove", { ...meta, id: 1 })).toBe(true);
    expect(validateCommand("face.hand.remove", { ...meta, label: "gpu-box" })).toBe(true);
    expect(validateCommand("face.hand.remove", { ...meta, id: 0, label: "gpu-box" })).toBe(true);
    expect(validateCommand("face.hand.remove", { ...meta, id: 2, label: "mac-studio" })).toBe(true);

    expect(validateCommand("face.hand.remove", meta)).toBe(false);
    expect(validateCommand("face.hand.remove", { ...meta, id: 0 })).toBe(false);
    expect(validateCommand("face.hand.remove", { ...meta, id: -1, label: "gpu-box" })).toBe(false);
    expect(validateCommand("face.hand.remove", { ...meta, label: "   " })).toBe(false);
    expect(validateCommand("face.hand.remove", { ...meta, label: "bad\u007f" })).toBe(false);

    expect(validateResultData("hand.remove", { id: 1, label: "gpu-box", disconnected: true })).toBe(true);
    expect(validateResultData("hand.remove", { id: 2, label: "mac-studio", disconnected: false })).toBe(true);
    expect(validateResultData("hand.remove", { id: 0, label: "gpu-box", disconnected: false })).toBe(false);
    expect(validateResultData("hand.remove", { id: 1, label: "", disconnected: false })).toBe(false);
  });
});

describe("sdk.hands credential management actions", () => {
  it("gates listCredentials, add and remove on hands_manage.v1 and face:hands:manage", async () => {
    const missingFeature = setup(false, true);
    await missingFeature.sdk.connect(credentials);
    await expect(missingFeature.sdk.hands.listCredentials()).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(missingFeature.sdk.hands.add("gpu-box")).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(missingFeature.sdk.hands.remove({ id: 1 })).rejects.toMatchObject({ code: "feature_unavailable" });

    const missingScope = setup(true, false);
    await missingScope.sdk.connect(credentials);
    const sentBefore = missingScope.transport.sent.length;
    await expect(missingScope.sdk.hands.listCredentials()).rejects.toMatchObject({ code: "not_permitted" });
    await expect(missingScope.sdk.hands.add("gpu-box")).rejects.toMatchObject({ code: "not_permitted" });
    await expect(missingScope.sdk.hands.remove({ id: 1 })).rejects.toMatchObject({ code: "not_permitted" });
    expect(missingScope.transport.sent).toHaveLength(sentBefore);
  });

  it("lists credentials, creates one-time credentials without retaining secrets in SDK state, and removes online/offline Hands", async () => {
    const { sdk, transport } = setup(true, true);
    transport.overrides.set("face.hand.list", call => transport.result(call, {
      hands: [
        { hand_id: "gpu-box", hostname: "gpu01", os: "linux", arch: "amd64", connected: true },
        { hand_id: "keep-online", hostname: "keep01", os: "linux", arch: "arm64", connected: true },
      ],
    }));
    transport.overrides.set("face.hand.credentials.list", call => transport.result(call, {
      credentials: [onlineCred, offlineCred],
      hand_url: handUrl,
    }));
    transport.overrides.set("face.hand.add", call => {
      expect(call.payload.label).toBe("edge-node");
      transport.result(call, addedResult);
    });
    transport.overrides.set("face.hand.remove", call => {
      if (call.payload.id === 1) {
        transport.result(call, { id: 1, label: "gpu-box", disconnected: true });
      } else {
        transport.result(call, { id: 2, label: String(call.payload.label ?? "mac-studio"), disconnected: false });
      }
    });

    await sdk.connect(credentials);
    expect(transport.last("face.capabilities.get").payload.accept_features).toContain(F.HandsManage);

    const listed = await sdk.hands.listCredentials();
    expect(listed).toEqual({
      credentials: [onlineCred, offlineCred],
      hand_url: handUrl,
    });

    const created = await sdk.hands.add("edge-node");
    expect(created).toEqual(addedResult);
    // Secrets must NEVER be retained in SDK state.
    const serializedState = JSON.stringify(sdk.getState());
    expect(serializedState).not.toContain(token);
    expect(serializedState).not.toContain(applicationKey);

    expect(sdk.getState().hands["gpu-box"]?.connected).toBe(true);
    const removedOnline = await sdk.hands.remove({ id: 1 });
    expect(removedOnline).toEqual({ id: 1, label: "gpu-box", disconnected: true });
    expect(sdk.getState().hands["gpu-box"]).toBeUndefined();
    expect(sdk.getState().hands["keep-online"]?.connected).toBe(true);

    const removedOffline = await sdk.hands.remove({ label: "mac-studio" });
    expect(removedOffline).toEqual({ id: 2, label: "mac-studio", disconnected: false });
  });

  it("propagates conflict and hand_not_found errors from Mind", async () => {
    const { sdk, transport } = setup(true, true);
    transport.overrides.set("face.hand.add", call => transport.fail(call, "conflict"));
    transport.overrides.set("face.hand.remove", call => transport.fail(call, "hand_not_found"));

    await sdk.connect(credentials);
    await expect(sdk.hands.add("gpu-box")).rejects.toMatchObject({ code: "conflict" });
    await expect(sdk.hands.remove({ id: 999 })).rejects.toMatchObject({ code: "hand_not_found" });
  });
});
