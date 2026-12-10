import { normalizeCredentials } from "../transport/direct.js";
import { errorCode, SDKError, type ConnectCredentials, type MindTransport } from "../transport/transport.js";
import type { State } from "../stores/state.js";

export interface SessionInfo {
  readonly authenticated: boolean;
  readonly serverUrl?: string;
  readonly label?: string;
  readonly principalId?: string;
  readonly upstreamGeneration: number;
  /** @deprecated Tab leases are no longer used. Always zero. */
  readonly leaseEpoch: number;
}

interface SessionHost {
  state(): State;
  patch(patch: Partial<State>): void;
  advance(): number;
  reset(reason?: string): void;
  event(type: string, raw: string): void;
  reconcile(generation: number): Promise<void>;
}

export class SessionConnection {
  private principalId = "";
  private attempt = 0;
  private reconnectTimer?: ReturnType<typeof setTimeout>;
  private failures = 0;
  private disposed = false;

  constructor(
    private readonly transport: MindTransport,
    private readonly host: SessionHost,
    private readonly options: { backoffMin: number; backoffMax: number },
  ) {}

  bindPrincipal(id: string, label: string): boolean {
    if (label !== this.host.state().label || (this.principalId && this.principalId !== id)) {
      this.invalidate("principal_changed");
      return false;
    }
    this.principalId = id;
    return true;
  }

  async connect(credentials: ConnectCredentials): Promise<SessionInfo> {
    if (this.disposed) throw new SDKError("disposed");
    const normalized = normalizeCredentials(credentials);
    this.invalidate();
    this.transport.setCredentials(normalized);
    this.host.patch({ serverUrl: normalized.serverUrl, browserStatus: "connecting" });
    await this.dial();
    const state = this.host.state();
    return {
      authenticated: state.authenticated, serverUrl: state.serverUrl, label: state.label,
      principalId: this.principalId || undefined, upstreamGeneration: state.upstreamGeneration, leaseEpoch: state.leaseEpoch,
    };
  }

  async disconnect(): Promise<void> {
    this.invalidate();
  }

  handleError(error: unknown): void {
    const code = errorCode(error);
    if (code === "unauthorized") this.invalidate(code);
    else if (code === "upstream_unavailable") this.lost(code);
  }

  retryReconciliation(): void {
    this.lost("upstream_unavailable");
  }

  invalidate(reason?: string): void {
    this.cancelAttempt();
    this.transport.clearCredentials();
    this.principalId = "";
    this.failures = 0;
    this.host.reset(reason);
  }

  dispose(): void {
    this.disposed = true;
    this.invalidate();
  }

  private async dial(): Promise<void> {
    const attempt = ++this.attempt;
    const current = () => this.attempt === attempt;
    const established = this.host.state().authenticated;
    const generation = this.host.advance();
    if (!current()) throw new SDKError("disconnected");
    this.host.patch({
      browserStatus: established ? "reconnecting" : "connecting",
      upstreamGeneration: this.host.state().upstreamGeneration + 1, notice: undefined,
    });
    if (!current()) throw new SDKError("disconnected");
    try {
      const session = await this.transport.openEvents({
        onEvent: (type, raw) => { if (current()) this.host.event(type, raw); },
        onError: error => {
          if (!current()) return;
          if (error.code === "unauthorized") this.invalidate(error.code);
          else this.lost(error.code === "disconnected" ? "upstream_unavailable" : error.code);
        },
      });
      if (!current()) throw new SDKError("disconnected");
      const label = session.client_id;
      if (established && this.host.state().label !== label) {
        this.invalidate("principal_changed");
        throw new SDKError("disconnected");
      }
      this.host.patch({ label, authenticated: true, browserStatus: "connected", mindStatus: "negotiating", tabStatus: "active" });
      if (!current()) throw new SDKError("disconnected");
      await this.host.reconcile(generation);
      if (!current()) throw new SDKError("disconnected");
      this.failures = 0;
    } catch (error) {
      if (!current()) throw error;
      const code = errorCode(error);
      if (code === "unauthorized" || !this.host.state().authenticated) {
        this.invalidate(code);
        throw error;
      }
      this.lost(code);
    }
  }

  private cancelAttempt(): void {
    this.attempt++;
    clearTimeout(this.reconnectTimer);
    this.reconnectTimer = undefined;
  }

  private lost(code: string): void {
    if (!this.host.state().authenticated || this.reconnectTimer !== undefined) return;
    this.cancelAttempt();
    this.transport.close();
    const delay = Math.min(this.options.backoffMax, this.options.backoffMin * 2 ** Math.min(20, this.failures++));
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined;
      void this.dial().catch(() => {});
    }, delay);
    this.host.advance();
    this.host.patch({ browserStatus: "reconnecting", mindStatus: "reconnecting", notice: { code } });
  }
}
