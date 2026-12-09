import { openFeature } from "../protocol/schema.js";
import type { FaceCapabilitiesResult, FaceEvent } from "../protocol/wire.js";
import type { FaceSDKState, DeepReadonly } from "../stores/state.js";

export type FaceCapabilities = DeepReadonly<FaceCapabilitiesResult>;
export interface ExtensionRuntimeContext {
  getState(): FaceSDKState;
  hasFeature(feature: string): boolean;
}
export interface FaceSDKExtension {
  readonly id: string;
  readonly requestedFeatures: readonly string[];
  validatePayload(type: string, payload: unknown): boolean;
  onEvent(event: Readonly<FaceEvent>, context: ExtensionRuntimeContext): void;
  onCapabilitiesChanged(capabilities: FaceCapabilities, context: ExtensionRuntimeContext): void;
  onReset(): void;
}

export class ExtensionRegistry {
  private readonly registered = new Map<string, FaceSDKExtension>();

  constructor(
    private readonly context: ExtensionRuntimeContext,
    private readonly onFault: () => void,
  ) {}

  register(extension: FaceSDKExtension): () => void {
    if (!extension.id.trim() || this.registered.has(extension.id) || !extension.requestedFeatures.every(openFeature)) {
      throw new TypeError("Invalid or duplicate Face extension");
    }
    this.registered.set(extension.id, extension);
    return () => {
      if (this.registered.get(extension.id) !== extension) return;
      this.registered.delete(extension.id);
      this.run(() => extension.onReset());
    };
  }

  features(): string[] {
    return [...new Set([...this.registered.values()].flatMap(e => [...e.requestedFeatures]))];
  }

  validate(type: string, payload: unknown): boolean {
    return [...this.registered.values()].some(e => this.enabled(e) && this.accepts(e, type, payload));
  }

  event(event: Readonly<FaceEvent>): void {
    for (const e of this.registered.values()) {
      if (this.enabled(e) && this.accepts(e, event.type, event.data)) this.run(() => e.onEvent(event, this.context));
    }
  }

  capabilities(capabilities: FaceCapabilities): void {
    for (const e of this.registered.values()) this.run(() => e.onCapabilitiesChanged(capabilities, this.context));
  }

  reset(): void {
    for (const e of this.registered.values()) this.run(() => e.onReset());
  }

  private enabled(e: FaceSDKExtension): boolean {
    return e.requestedFeatures.every(feature => this.context.hasFeature(feature));
  }

  private accepts(e: FaceSDKExtension, type: string, data: unknown): boolean {
    try {
      return e.validatePayload(type, data) === true;
    } catch {
      this.onFault();
      return false;
    }
  }

  private run(fn: () => void): void {
    try { fn(); } catch { this.onFault(); }
  }
}
