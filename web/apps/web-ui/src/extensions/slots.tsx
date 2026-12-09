import { createContext, useContext, type ComponentType, type ReactNode } from "react";
import { useFaceState } from "../sdk/SDKProvider";

export interface SlotProps {
  "conversation-header-role": { conversationId: string; isDraft: boolean };
  "composer-above": { conversationId: string; isDraft: boolean };
  "activity-tabs": { conversationId?: string };
  "approval-card-role-context": { conversationId: string; approvalId: string };
  "new-conversation-role": { startDraft: () => void };
}

type Capability = "roles.v1" | "memory.v1" | "group_chat.v1";
export type SlotRegistry = {
  readonly [Name in keyof SlotProps]?: {
    readonly capability: Capability;
    readonly component: ComponentType<SlotProps[Name]>;
  };
};

const Slots = createContext<SlotRegistry>({});

export function SlotProvider({ registry, children }: { registry: SlotRegistry; children: ReactNode }) {
  return <Slots.Provider value={registry}>{children}</Slots.Provider>;
}

export function Slot<Name extends keyof SlotProps>({ name, context }: { name: Name; context: SlotProps[Name] }) {
  const registration = useContext(Slots)[name];
  const state = useFaceState();
  if (!registration || !state.authenticated || !state.capabilities?.features.includes(registration.capability)) return null;
  const Content: ComponentType<SlotProps[Name]> = registration.component;
  return <Content {...context} />;
}
