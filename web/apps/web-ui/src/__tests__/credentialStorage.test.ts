import { afterEach, expect, test, vi } from "vitest";
import {
  CREDENTIALS_STORAGE_KEY,
  LAST_HINT_STORAGE_KEY,
  clearLastServer,
  clearSavedCredentials,
  isCredentialInvalidCode,
  loadLastServer,
  loadSavedCredentials,
  saveCredentials,
} from "../sdk/credentialStorage";

const hint = { serverUrl: "https://mind.example:15707" };
const credentials = { ...hint, token: " test-token " };

afterEach(() => vi.restoreAllMocks());

test("saves normalized credentials and a separate hint, then clears them independently", () => {
  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServer()).toBeNull();

  const legacy = { ...credentials, serverUrl: ` ${hint.serverUrl} `, label: "desk", applicationKey: "legacy-key" };
  saveCredentials(legacy);

  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBe(JSON.stringify(credentials));
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBe(JSON.stringify(hint));
  expect(loadSavedCredentials()).toEqual(credentials);
  expect(loadLastServer()).toEqual(hint);

  clearSavedCredentials();
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBeNull();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBe(JSON.stringify(hint));
  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServer()).toEqual(hint);

  clearLastServer();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBeNull();
  expect(loadLastServer()).toBeNull();
});

test("strips legacy fields from the stored records when loading them", () => {
  window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, JSON.stringify({
    ...credentials,
    serverUrl: ` ${hint.serverUrl} `,
    label: "desk",
    applicationKey: "legacy-key",
  }));
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, JSON.stringify({
    serverUrl: ` ${hint.serverUrl} `,
    label: "desk",
    applicationKey: "legacy-key",
  }));

  expect(loadSavedCredentials()).toEqual(credentials);
  expect(loadLastServer()).toEqual(hint);
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBe(JSON.stringify(credentials));
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBe(JSON.stringify(hint));
});

test.each([
  ["invalid JSON", "{"],
  ["null", "null"],
  ["array", "[]"],
  ["missing token", JSON.stringify(hint)],
  ["non-string server URL", JSON.stringify({ ...credentials, serverUrl: 42 })],
  ["non-string token", JSON.stringify({ ...credentials, token: 42 })],
  ["empty token", JSON.stringify({ ...credentials, token: "" })],
])("removes a corrupted credential record (%s) and keeps the hint", (_reason, record) => {
  window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, record);
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, JSON.stringify(hint));

  expect(loadSavedCredentials()).toBeNull();
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBeNull();
  expect(loadLastServer()).toEqual(hint);
});

test.each([
  ["invalid JSON", "{"],
  ["null", "null"],
  ["array", "[]"],
  ["missing server URL", JSON.stringify({ label: "legacy" })],
  ["non-string server URL", JSON.stringify({ ...hint, serverUrl: null })],
])("removes a corrupted hint (%s)", (_reason, record) => {
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, record);

  expect(loadLastServer()).toBeNull();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBeNull();
});

test("tolerates storage reads rejected with SecurityError", () => {
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
    throw new DOMException("Storage is blocked", "SecurityError");
  });

  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServer()).toBeNull();
});

test("tolerates storage writes rejected with QuotaExceededError", () => {
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });

  expect(() => saveCredentials(credentials)).not.toThrow();
  expect(window.localStorage).toHaveLength(0);
});

test("tolerates storage removals rejected with SecurityError, including corrupted entries", () => {
  window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, "{");
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, "{");
  vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
    throw new DOMException("Storage is blocked", "SecurityError");
  });

  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServer()).toBeNull();
  expect(() => clearSavedCredentials()).not.toThrow();
  expect(() => clearLastServer()).not.toThrow();
});

test.each([
  ["unauthorized", true],
  ["principal_changed", true],
  ["principal_drift", true],
  ["invalid_credentials", true],
  ["upstream_unavailable", false],
  [undefined, false],
] as const)("classifies credential invalidation for %s", (code, invalid) => {
  expect(isCredentialInvalidCode(code)).toBe(invalid);
});
