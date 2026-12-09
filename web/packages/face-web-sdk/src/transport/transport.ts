import type { FaceErrorCode, FaceResult } from "../protocol/wire.js";
import type { CommandPayload, CommandType } from "../protocol/validators.js";

export interface ConnectCredentials {
  readonly serverUrl: string;
  readonly label: string;
  readonly token: string;
  readonly applicationKey: string;
}

export interface EventStreamListener {
  onError(error: TransportError): void;
  onEvent(type: string, data: string): void;
}

export interface MindTransport {
  setCredentials(credentials: ConnectCredentials): void;
  clearCredentials(): void;
  // Resolves after the current stream has received and validated registered.
  openEvents(listener: EventStreamListener): Promise<void>;
  close(): void;
  // Resolves only after the command POST returns HTTP 202.
  send<K extends CommandType>(type: K, payload: CommandPayload<K>, signal: AbortSignal): Promise<void>;
}

export type TransportErrorCode =
  "invalid_server_url" | "invalid_credentials" | "invalid_response" | "http_error" |
  "unauthorized" | "client_occupied" | "upstream_unavailable" | "upstream_busy" |
  "disconnected" | "tab_not_active";

export class TransportError extends Error {
  readonly name = "TransportError";
  constructor(readonly code: TransportErrorCode, readonly status = 0) {
    super(code);
  }

  get retryable(): boolean { return this.code === "upstream_unavailable" || this.code === "upstream_busy"; }
}

export class FaceCommandError extends Error {
  readonly name = "FaceCommandError";
  constructor(readonly code: FaceErrorCode, readonly retryable = false, readonly chatResult?: FaceResult) {
    super(code);
  }
}

export class SDKError extends Error {
  readonly name = "SDKError";
  constructor(readonly code: "disconnected" | "command_timeout" | "duplicate_request" | "invalid_command" |
    "invalid_response" | "disposed" | "not_ready" | "not_permitted" | "operation_pending" | "feature_unavailable") {
    super(code);
  }
}

export function errorCode(error: unknown): string {
  return error instanceof TransportError || error instanceof FaceCommandError || error instanceof SDKError
    ? error.code : "upstream_unavailable";
}
