import { plain, utf8Bytes, type Infer } from "./schema.js";
import * as wire from "./wire.js";
import { validCommandData, validResult, validSnapshot, validDomainEvent } from "./semantics.js";

export type CommandType = keyof typeof wire.commandSchemas;
export type CommandPayload<K extends CommandType> = Infer<(typeof wire.commandSchemas)[K]>;
export type Operation = CommandType extends `face.${infer O}` ? O : never;
export type ResultOperation = keyof typeof wire.resultSchemas;
export type ResultData<O extends ResultOperation> = Infer<(typeof wire.resultSchemas)[O]>;
export type DomainEventType = keyof typeof wire.eventDataSchemas;
type EventBase = Omit<wire.FaceEvent, "type" | "data">;
export type DomainEvent = {
  [K in DomainEventType]: EventBase & { type: K; data: Infer<(typeof wire.eventDataSchemas)[K]> };
}[DomainEventType];

export const serverSchemas = wire.serverSchemas;
export type ServerMessageType = keyof typeof serverSchemas;
export type ServerPayload<K extends ServerMessageType> = Infer<(typeof serverSchemas)[K]>;
export type ServerMessage = {
  [K in ServerMessageType]: { type: K; payload: ServerPayload<K> };
}[ServerMessageType];

export const serverMessageTypes = Object.freeze(Object.keys(serverSchemas) as ServerMessageType[]);

export function commandPath(commandType: string): string {
  if (!Object.hasOwn(wire.commandSchemas, commandType)) throw new TypeError("Unknown Face command");
  return commandType.slice(5).replaceAll(".", "/");
}

export function validateCommand<K extends CommandType>(type: K, value: unknown): value is CommandPayload<K> {
  return Object.hasOwn(wire.commandSchemas, type) && wire.commandSchemas[type](value) && validCommandData(type, value);
}

export function isResultOperation(operation: string): operation is ResultOperation {
  return Object.hasOwn(wire.resultSchemas, operation);
}

export function validateResultData<O extends ResultOperation>(operation: O, data: unknown, extraFeatures?: readonly string[]): data is ResultData<O>;
export function validateResultData(operation: string, data: unknown, extraFeatures?: readonly string[]): boolean;
export function validateResultData(operation: string, data: unknown, extraFeatures: readonly string[] = []): boolean {
  if (!isResultOperation(operation) || !wire.resultSchemas[operation](data) || !validResult(operation, data)) return false;
  if (operation !== "capabilities.get" || !wire.FaceCapabilitiesResult(data)) return true;
  const features = new Set<string>([...Object.values(wire.FaceFeature), ...extraFeatures]);
  return data.features.every(feature => features.has(feature));
}

export function validResultEnvelope(v: wire.FaceResult): boolean {
  return (!v.chat_id || (!!v.conversation_id && v.data === undefined)) &&
    (v.status === "succeeded" ? !v.error_code && !v.error : !!v.error_code && !!v.error);
}

export function validateServerMessage<K extends ServerMessageType>(
  type: K, payload: unknown, validateExtension?: (type: string, payload: unknown) => boolean,
): payload is ServerPayload<K>;
export function validateServerMessage(
  type: string, payload: unknown, validateExtension?: (type: string, payload: unknown) => boolean,
): boolean;
export function validateServerMessage(
  type: string, payload: unknown, validateExtension?: (type: string, payload: unknown) => boolean,
): boolean {
  if (!Object.hasOwn(serverSchemas, type) || !serverSchemas[type as ServerMessageType](payload)) return false;
  switch (type) {
    case "face.accepted":
      return wire.FaceAccepted(payload) && (!payload.chat_id || (payload.operation === "chat" && !!payload.conversation_id));
    case "face.result":
      return wire.FaceResult(payload) && validResultEnvelope(payload);
    case "face.snapshot":
      return wire.FaceSnapshot(payload) && validSnapshot(payload.snapshot);
    case "face.event":
      return wire.FaceEvent(payload) && validateEvent(payload, validateExtension);
    case "face.chat.delta": {
      if (!wire.FaceChatDelta(payload)) return false;
      const bytes = utf8Bytes(payload.delta);
      const limit = payload.kind === "thinking" ? wire.MAX_REASONING_BYTES : wire.MAX_CHAT_STREAM_BYTES;
      return bytes > 0 && bytes <= 4096 && payload.seq <= wire.MAX_THINKING_STREAM_CHUNKS && payload.offset + bytes <= limit;
    }
    case "face.chat.stream.end":
      return wire.FaceChatStreamEnd(payload) && payload.last_seq <= wire.MAX_THINKING_STREAM_CHUNKS &&
        payload.complete === (payload.status === "succeeded");
    case "face.run.progress":
    case "face.chat.tool.progress":
      return "data" in payload && typeof payload.data === "string" && payload.data.length > 0 && utf8Bytes(payload.data) <= 4096;
    default: return true;
  }
}

export function isDomainEvent(event: wire.FaceEvent): event is DomainEvent {
  return Object.hasOwn(wire.eventDataSchemas, event.type);
}

function validateEvent(event: wire.FaceEvent, extension?: (type: string, payload: unknown) => boolean): boolean {
  if (!isDomainEvent(event)) return extension?.(event.type, event.data) === true;
  if (!wire.eventDataSchemas[event.type](event.data)) return false;
  if (event.type === "hand.connected" || event.type === "hand.disconnected") {
    return !event.conversation_id && !event.request_id;
  }
  if (!event.conversation_id) return false;
  if (event.type.startsWith("chat.") || event.type.startsWith("compact.")) {
    if (!event.request_id) return false;
    if (event.type.startsWith("chat.") && (!plain(event.data) || !("request_id" in event.data) || event.data.request_id !== event.request_id)) return false;
  }
  return validDomainEvent(event);
}
