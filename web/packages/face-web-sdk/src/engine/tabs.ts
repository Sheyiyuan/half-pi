export interface TabChannel {
  postMessage(message: unknown): void;
  addEventListener(type: "message", listener: (event: { data: unknown }) => void): void;
  close(): void;
}

export type BroadcastChannelFactory = (name: string) => TabChannel | undefined;

export const browserTabChannel: BroadcastChannelFactory = name =>
  typeof globalThis.BroadcastChannel === "function" ? new BroadcastChannel(name) : undefined;

type Lease = { tabId: string; leaseEpoch: number };
type TabMessage = Lease & (
  { type: "probe" | "claim" } | { type: "lease"; to?: string } | { type: "released"; to: string }
);

function tabMessage(data: unknown): data is TabMessage {
  if (typeof data !== "object" || !data) return false;
  const value = data as Partial<TabMessage> & { to?: unknown };
  return typeof value.tabId === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(value.tabId) &&
    typeof value.leaseEpoch === "number" && Number.isSafeInteger(value.leaseEpoch) && value.leaseEpoch >= 0 &&
    (value.type === "probe" || value.type === "claim" ||
      (value.type === "lease" && (value.to === undefined || typeof value.to === "string")) ||
      (value.type === "released" && typeof value.to === "string"));
}

function newer(candidate: Lease, current?: Lease): boolean {
  return !current || candidate.leaseEpoch > current.leaseEpoch ||
    (candidate.leaseEpoch === current.leaseEpoch && candidate.tabId > current.tabId);
}

export class TabCoordinator {
  private channel?: TabChannel;
  private readonly waits = new Set<(message?: TabMessage) => void>();
  private holder?: Lease;
  private latestClaim?: Lease;
  private epoch = 0;

  constructor(
    serverUrl: string,
    label: string,
    private readonly tabId: string,
    factory: BroadcastChannelFactory,
    private readonly waitMs: number,
    private readonly supersede: (epoch: number) => void,
  ) {
    try {
      this.channel = factory("half-pi-face-tabs:" + serverUrl + "|" + label);
      this.channel?.addEventListener("message", ({ data }) => this.receive(data));
    } catch {
      this.channel?.close();
      this.channel = undefined;
    }
  }

  get leaseEpoch(): number { return this.epoch; }

  async probe(): Promise<boolean> {
    if (!this.channel || this.holder?.tabId === this.tabId) return false;
    const peer = this.waitFor(message => message.type === "lease");
    this.send({ type: "probe", tabId: this.tabId, leaseEpoch: this.epoch });
    return peer;
  }

  activate(): void {
    if (this.holder?.tabId === this.tabId) return;
    this.holder = { tabId: this.tabId, leaseEpoch: ++this.epoch };
    this.send({ ...this.holder, type: "lease" });
  }

  async claim(): Promise<void> {
    const previous = this.holder?.tabId;
    const claim = { type: "claim" as const, tabId: this.tabId, leaseEpoch: ++this.epoch };
    this.holder = this.latestClaim = claim;
    // If an owner was found by the probe, wait for its abort acknowledgment.
    const released = previous && previous !== this.tabId
      ? this.waitFor(message => message.type === "released" && message.tabId === previous && message.leaseEpoch === claim.leaseEpoch)
      : undefined;
    this.send(claim);
    await released;
  }

  relinquish(): void {
    if (this.holder?.tabId === this.tabId) this.holder = undefined;
  }

  close(): void {
    this.channel?.close();
    this.channel = undefined;
    for (const finish of this.waits) finish();
  }

  private receive(data: unknown): void {
    if (!tabMessage(data) || data.tabId === this.tabId) return;
    if ("to" in data && data.to !== undefined && data.to !== this.tabId) return;
    if (data.type === "probe") {
      if (this.holder?.tabId === this.tabId) this.send({ ...this.holder, type: "lease", to: data.tabId });
      return;
    }
    this.epoch = Math.max(this.epoch, data.leaseEpoch);
    if (data.type === "lease") {
      if (this.latestClaim && newer(this.latestClaim, data)) return;
      if (newer(data, this.holder)) this.holder = data;
    } else if (data.type === "claim") {
      if (!newer(data, this.holder ?? this.latestClaim)) return;
      const held = this.holder?.tabId === this.tabId;
      this.holder = this.latestClaim = data;
      this.supersede(data.leaseEpoch);
      if (held) this.send({ type: "released", tabId: this.tabId, leaseEpoch: data.leaseEpoch, to: data.tabId });
    }
    for (const finish of this.waits) finish(data);
  }

  private waitFor(matches: (message: TabMessage) => boolean): Promise<boolean> {
    return new Promise(resolve => {
      const finish = (message?: TabMessage) => {
        if (message && !matches(message)) return;
        clearTimeout(timer);
        this.waits.delete(finish);
        resolve(!!message);
      };
      const timer = setTimeout(finish, this.waitMs);
      this.waits.add(finish);
    });
  }

  private send(message: TabMessage): void {
    this.channel?.postMessage(message);
  }
}
