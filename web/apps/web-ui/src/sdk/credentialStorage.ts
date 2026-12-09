import type { ConnectCredentials } from "@half-pi/face-web-sdk";

export const CREDENTIALS_STORAGE_KEY = "half-pi.face.credentials.v1";
export const LAST_HINT_STORAGE_KEY = "half-pi.face.last-login.v1";

export type LastServerAndLabel = { serverUrl: string; label: string };

export function isCredentialInvalidCode(code?: string): boolean {
  return code === "unauthorized" || code === "principal_changed" ||
    code === "principal_drift" || code === "invalid_credentials";
}

function isLastServerAndLabel(value: unknown): value is LastServerAndLabel {
  return typeof value === "object" && value !== null && !Array.isArray(value) &&
    "serverUrl" in value && typeof value.serverUrl === "string" &&
    "label" in value && typeof value.label === "string" && value.label.trim().length > 0;
}

function isConnectCredentials(value: unknown): value is ConnectCredentials {
  return isLastServerAndLabel(value) &&
    "token" in value && typeof value.token === "string" && value.token.length > 0 &&
    "applicationKey" in value && typeof value.applicationKey === "string" && value.applicationKey.length > 0;
}

function removeEntry(key: string): void {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // 存储可能被浏览器禁用。
  }
}

function readEntry<T>(key: string, isValid: (value: unknown) => value is T): T | null {
  let raw: string | null;
  try {
    raw = window.localStorage.getItem(key);
  } catch {
    return null;
  }
  if (raw === null) return null;

  try {
    const value: unknown = JSON.parse(raw);
    if (isValid(value)) return value;
  } catch {
    // 损坏的 JSON 和字段无效的记录采取相同的清除路径。
  }
  removeEntry(key);
  return null;
}

export function loadSavedCredentials(): ConnectCredentials | null {
  const saved = readEntry(CREDENTIALS_STORAGE_KEY, isConnectCredentials);
  if (!saved) return null;
  return {
    serverUrl: saved.serverUrl.trim(),
    label: saved.label.trim(),
    token: saved.token,
    applicationKey: saved.applicationKey,
  };
}

export function saveCredentials(creds: ConnectCredentials): void {
  const hint = { serverUrl: creds.serverUrl.trim(), label: creds.label.trim() };
  try {
    window.localStorage.setItem(CREDENTIALS_STORAGE_KEY, JSON.stringify({
      ...hint,
      token: creds.token,
      applicationKey: creds.applicationKey,
    }));
  } catch {
    // 保存失败不影响当前登录。
  }
  try {
    window.localStorage.setItem(LAST_HINT_STORAGE_KEY, JSON.stringify(hint));
  } catch {
    // 登录提示也可能无法保存。
  }
}

export function clearSavedCredentials(): void {
  removeEntry(CREDENTIALS_STORAGE_KEY);
}

export function clearLastServerAndLabel(): void {
  removeEntry(LAST_HINT_STORAGE_KEY);
}

export function loadLastServerAndLabel(): LastServerAndLabel | null {
  const hint = loadSavedCredentials() ?? readEntry(LAST_HINT_STORAGE_KEY, isLastServerAndLabel);
  return hint ? { serverUrl: hint.serverUrl.trim(), label: hint.label.trim() } : null;
}
