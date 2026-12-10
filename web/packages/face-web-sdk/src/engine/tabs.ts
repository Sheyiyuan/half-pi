/** @deprecated Face streams are independent of other browser tabs. */
export interface TabChannel {
  addEventListener(type: "message", listener: (event: { data: unknown }) => void): void;
  postMessage(message: unknown): void;
  close(): void;
}

/** @deprecated The SDK no longer opens a tab channel. */
export type BroadcastChannelFactory = (name: string) => TabChannel | undefined;
