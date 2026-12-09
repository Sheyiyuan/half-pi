import { afterEach, expect, test, vi } from "vitest";
import {
  CREDENTIALS_STORAGE_KEY,
  LAST_HINT_STORAGE_KEY,
  clearLastServerAndLabel,
  clearSavedCredentials,
  isCredentialInvalidCode,
  loadLastServerAndLabel,
  loadSavedCredentials,
  saveCredentials,
} from "../sdk/credentialStorage";

const hint = { serverUrl: "https://mind.example:15707", label: "desk" };
const credentials = { ...hint, token: " test-token ", applicationKey: " test-key " };

afterEach(() => vi.restoreAllMocks());

test("saves normalized credentials and a separate hint, then clears them independently", () => {
  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServerAndLabel()).toBeNull();

  saveCredentials({ ...credentials, serverUrl: ` ${hint.serverUrl} `, label: ` ${hint.label} ` });

  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBe(JSON.stringify(credentials));
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBe(JSON.stringify(hint));
  expect(loadSavedCredentials()).toEqual(credentials);
  expect(loadLastServerAndLabel()).toEqual(hint);

  const staleHint = { serverUrl: " https://previous.example ", label: " previous " };
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, JSON.stringify(staleHint));
  expect(loadLastServerAndLabel()).toEqual(hint);

  clearSavedCredentials();
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBeNull();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBe(JSON.stringify(staleHint));
  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServerAndLabel()).toEqual({ serverUrl: "https://previous.example", label: "previous" });

  clearLastServerAndLabel();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBeNull();
  expect(loadLastServerAndLabel()).toBeNull();
});

test("normalizes a credential record on load and returns only the expected fields", () => {
  window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, JSON.stringify({
    ...credentials,
    serverUrl: ` ${hint.serverUrl} `,
    label: ` ${hint.label} `,
    extra: "ignored",
  }));

  expect(loadSavedCredentials()).toEqual(credentials);
  expect(loadLastServerAndLabel()).toEqual(hint);
});

test.each([
  ["invalid JSON", "{"],
  ["null", "null"],
  ["array", "[]"],
  ["missing secrets", JSON.stringify(hint)],
  ["non-string server URL", JSON.stringify({ ...credentials, serverUrl: 42 })],
  ["blank label", JSON.stringify({ ...credentials, label: " " })],
  ["empty token", JSON.stringify({ ...credentials, token: "" })],
  ["empty application key", JSON.stringify({ ...credentials, applicationKey: "" })],
])("removes a corrupted credential record (%s) and keeps the hint", (_reason, record) => {
  window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, record);
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, JSON.stringify(hint));

  expect(loadSavedCredentials()).toBeNull();
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBeNull();
  expect(loadLastServerAndLabel()).toEqual(hint);
});

test.each([
  ["invalid JSON", "{"],
  ["null", "null"],
  ["array", "[]"],
  ["missing label", JSON.stringify({ serverUrl: hint.serverUrl })],
  ["non-string server URL", JSON.stringify({ ...hint, serverUrl: null })],
  ["blank label", JSON.stringify({ ...hint, label: " " })],
])("removes a corrupted hint (%s)", (_reason, record) => {
  window.localStorage.setItem(LAST_HINT_STORAGE_KEY, record);

  expect(loadLastServerAndLabel()).toBeNull();
  expect(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)).toBeNull();
});

test("tolerates storage reads rejected with SecurityError", () => {
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
    throw new DOMException("Storage is blocked", "SecurityError");
  });

  expect(loadSavedCredentials()).toBeNull();
  expect(loadLastServerAndLabel()).toBeNull();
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
  expect(loadLastServerAndLabel()).toBeNull();
  expect(() => clearSavedCredentials()).not.toThrow();
  expect(() => clearLastServerAndLabel()).not.toThrow();
});

test.each([
  ["unauthorized", true],
  ["principal_changed", true],
  ["principal_drift", true],
  ["invalid_credentials", true],
  ["upstream_unavailable", false],
  ["client_occupied", false],
  [undefined, false],
] as const)("classifies credential invalidation for %s", (code, invalid) => {
  expect(isCredentialInvalidCode(code)).toBe(invalid);
});
