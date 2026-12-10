import type { ConnectCredentials } from "@half-pi/face-web-sdk";

export const CREDENTIALS_STORAGE_KEY = "half-pi.face.credentials.v1";
export const LAST_HINT_STORAGE_KEY = "half-pi.face.last-login.v1";

type LastServer = Pick<ConnectCredentials, "serverUrl">;

export function isCredentialInvalidCode(code?: string): boolean {
  return code === "unauthorized" || code === "principal_changed" ||
    code === "principal_drift" || code === "invalid_credentials";
}

function isLastServer(value: unknown): value is LastServer {
  return typeof value === "object" && value !== null && !Array.isArray(value) &&
    "serverUrl" in value && typeof value.serverUrl === "string";
}

function isConnectCredentials(value: unknown): value is ConnectCredentials {
  return isLastServer(value) && "token" in value && typeof value.token === "string" && value.token.length > 0;
}

function removeEntry(key: string): void {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // 存储可能被浏览器禁用。
  }
}

function writeEntry(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // 保存失败不影响当前登录。
  }
}

function readEntry<T>(key: string, sanitize: (value: unknown) => T | null): T | null {
  let raw: string | null;
  try {
    raw = window.localStorage.getItem(key);
  } catch {
    return null;
  }
  if (raw === null) return null;

  try {
    const value = sanitize(JSON.parse(raw));
    if (value) {
      const cleaned = JSON.stringify(value);
      if (cleaned !== raw) writeEntry(key, cleaned);
      return value;
    }
  } catch {
    // 损坏的 JSON 和字段无效的记录采取相同的清除路径。
  }
  removeEntry(key);
  return null;
}

export function loadSavedCredentials(): ConnectCredentials | null {
  return readEntry(CREDENTIALS_STORAGE_KEY, value => isConnectCredentials(value)
    ? { serverUrl: value.serverUrl.trim(), token: value.token } : null);
}

export function saveCredentials(creds: ConnectCredentials): void {
  const hint = { serverUrl: creds.serverUrl.trim() };
  writeEntry(CREDENTIALS_STORAGE_KEY, JSON.stringify({ ...hint, token: creds.token }));
  writeEntry(LAST_HINT_STORAGE_KEY, JSON.stringify(hint));
}

export function clearSavedCredentials(): void {
  removeEntry(CREDENTIALS_STORAGE_KEY);
}

export function clearLastServer(): void {
  removeEntry(LAST_HINT_STORAGE_KEY);
}

export function loadLastServer(): LastServer | null {
  return readEntry(LAST_HINT_STORAGE_KEY, value => isLastServer(value) ? { serverUrl: value.serverUrl.trim() } : null);
}
