import { normalizeCredentials } from "../transport/direct.js";
import {
  errorCode, SDKError, TransportError, type ConnectCredentials, type MindTransport,
} from "../transport/transport.js";
import type { State } from "../stores/state.js";
import { TabCoordinator, type BroadcastChannelFactory } from "./tabs.js";

export interface SessionInfo {
  readonly authenticated: boolean;
  readonly serverUrl?: string;
  readonly label?: string;
  readonly principalId?: string;
  readonly upstreamGeneration: number;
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

const releaseDelays = [25, 75, 150];

export class SessionConnection {
  private principalId = "";
  private tabs?: TabCoordinator;
  private attempt = 0;
  private reconnectTimer?: ReturnType<typeof setTimeout>;
  private handoff?: AbortController;
  private failures = 0;
  private disposed = false;
  private claimPending = false;

  constructor(
    private readonly transport: MindTransport,
    private readonly host: SessionHost,
    private readonly options: {
      backoffMin: number; backoffMax: number; tabChannel: BroadcastChannelFactory; tabWaitMs: number;
    },
  ) {}

  bindPrincipal(id: string, label: string): boolean {
    if (label !== this.host.state().label || (this.principalId && this.principalId !== id)) {
      this.invalidate("principal_changed");
      return false;
    }
    this.principalId = id;
    return true;
  }

  connect(credentials: ConnectCredentials): Promise<SessionInfo> {
    if (this.disposed) return Promise.reject(new SDKError("disposed"));
    try {
      const normalized = normalizeCredentials(credentials);
      this.invalidate();
      this.transport.setCredentials(normalized);
      const { label, serverUrl } = normalized;
      const tabs = new TabCoordinator(serverUrl, label, this.host.state().tabId,
        this.options.tabChannel, this.options.tabWaitMs, epoch => this.supersede(epoch));
      this.tabs = tabs;
      this.host.patch({ label, serverUrl, browserStatus: "connecting" });
      return this.initialDial(tabs);
    } catch (error) {
      return Promise.reject(error);
    }
  }

  async disconnect(): Promise<void> {
    this.invalidate();
  }

  async claimActiveTab(): Promise<void> {
    const tabs = this.tabs;
    if (!tabs || !this.host.state().authenticated) throw new TransportError("unauthorized");
    if (this.claimPending) throw new SDKError("operation_pending");
    if (this.host.state().tabStatus === "active") return;
    this.claimPending = true;
    const attempt = this.attempt;
    try {
      await tabs.claim();
      if (this.tabs !== tabs || this.attempt !== attempt) throw new SDKError("disconnected");
      await this.dial(tabs, true);
    } finally {
      if (this.tabs === tabs) this.claimPending = false;
    }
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
    this.stop(true);
    this.tabs?.close();
    this.tabs = undefined;
    this.claimPending = false;
    this.principalId = "";
    this.failures = 0;
    this.host.reset(reason);
  }

  dispose(): void {
    this.disposed = true;
    this.invalidate();
  }

  private async initialDial(tabs: TabCoordinator): Promise<SessionInfo> {
    const attempt = this.attempt;
    if (await tabs.probe()) {
      if (this.tabs === tabs && attempt === this.attempt) this.standby(tabs);
    } else if (this.tabs === tabs && attempt === this.attempt) {
      await this.dial(tabs);
    }
    if (this.tabs !== tabs) throw new SDKError("disconnected");
    const s = this.host.state();
    return {
      authenticated: s.authenticated, serverUrl: s.serverUrl, label: s.label, principalId: this.principalId || undefined,
      upstreamGeneration: s.upstreamGeneration, leaseEpoch: s.leaseEpoch,
    };
  }

  private async dial(tabs: TabCoordinator, fromHandoff = false): Promise<void> {
    const attempt = ++this.attempt;
    const current = () => this.tabs === tabs && this.attempt === attempt;
    const established = this.host.state().authenticated;
    const generation = this.host.advance();
    if (!current()) return;
    this.host.patch({
      browserStatus: established ? "reconnecting" : "connecting", tabStatus: "active",
      upstreamGeneration: this.host.state().upstreamGeneration + 1, leaseEpoch: tabs.leaseEpoch, notice: undefined,
    });
    if (!current()) return;
    const listener = {
      onEvent: (type: string, raw: string) => { if (current()) this.host.event(type, raw); },
      onError: (error: TransportError) => {
        if (!current()) return;
        if (error.code === "unauthorized") this.invalidate(error.code);
        else this.lost(error.code === "disconnected" ? "upstream_unavailable" : error.code);
      },
    };
    try {
      for (let retry = 0; current(); retry++) {
        try {
          await this.transport.openEvents(listener);
          break;
        } catch (error) {
          if (!current()) return;
          if (errorCode(error) !== "client_occupied") throw error;
          if ((established || fromHandoff) && releaseDelays[retry] !== undefined) {
            await this.waitForRelease(releaseDelays[retry]!);
            continue;
          }
          tabs.relinquish();
          if (!await tabs.probe()) throw error;
          if (current()) this.standby(tabs);
          return;
        }
      }
      if (!current()) return;
      tabs.activate();
      this.host.patch({ authenticated: true, browserStatus: "connected", mindStatus: "negotiating", leaseEpoch: tabs.leaseEpoch });
      if (!current()) return;
      await this.host.reconcile(generation);
      if (current()) this.failures = 0;
    } catch (error) {
      if (!current()) {
        if (this.tabs !== tabs) throw error;
        return;
      }
      const code = errorCode(error);
      if (code === "unauthorized" || !this.host.state().authenticated) {
        this.invalidate(code);
        throw error;
      }
      if (code === "client_occupied") {
        this.host.patch({ tabStatus: "inactive", browserStatus: "disconnected", mindStatus: "disconnected", notice: { code } });
        throw error;
      }
      this.lost(code);
    }
  }

  private waitForRelease(ms: number): Promise<void> {
    const controller = new AbortController();
    this.handoff = controller;
    return new Promise(resolve => {
      const finish = () => {
        clearTimeout(timer);
        this.handoff = undefined;
        resolve();
      };
      const timer = setTimeout(finish, ms);
      controller.signal.addEventListener("abort", finish, { once: true });
    });
  }

  private standby(tabs: TabCoordinator): void {
    this.stop();
    this.host.patch({
      authenticated: true, tabStatus: "standby", browserStatus: "disconnected", mindStatus: "disconnected",
      leaseEpoch: tabs.leaseEpoch, notice: { code: "tab_not_active" },
    });
  }

  private supersede(leaseEpoch: number): void {
    const state = this.host.state();
    this.stop();
    this.host.advance();
    this.host.patch({
      authenticated: true, tabStatus: state.tabStatus === "active" || state.tabStatus === "superseded" ? "superseded" : "standby", leaseEpoch,
      browserStatus: "disconnected", mindStatus: "disconnected", notice: { code: "tab_not_active" },
    });
  }

  private stop(clearCredentials = false): void {
    this.attempt++;
    if (clearCredentials) this.transport.clearCredentials();
    else this.transport.close();
    this.handoff?.abort();
    clearTimeout(this.reconnectTimer);
    this.reconnectTimer = undefined;
  }

  private lost(code: string): void {
    const tabs = this.tabs;
    if (!tabs || this.host.state().tabStatus !== "active" || this.reconnectTimer !== undefined) return;
    this.stop();
    const delay = Math.min(this.options.backoffMax, this.options.backoffMin * 2 ** Math.min(20, this.failures++));
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined;
      void this.dial(tabs).catch(() => {});
    }, delay);
    this.host.advance();
    this.host.patch({ browserStatus: "reconnecting", mindStatus: "reconnecting", notice: { code } });
  }
}
