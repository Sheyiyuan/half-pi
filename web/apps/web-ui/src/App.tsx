import { useLayoutEffect, useState } from "react";
import type { FaceWebSDK } from "@half-pi/face-web-sdk";
import { ThemeProvider } from "./components/Theme";
import { SlotProvider, type SlotRegistry } from "./extensions/slots";
import { AuthView } from "./features/auth/AuthView";
import { Workbench } from "./layouts/Workbench";
import { SDKProvider, useFaceState } from "./sdk/SDKProvider";
import { replaceConversationLocation, requestedConversation } from "./sdk/conversationLocation";

const emptySlots: SlotRegistry = {};

export function App({ sdk, slots = emptySlots }: { sdk?: FaceWebSDK; slots?: SlotRegistry }) {
  return <ThemeProvider>
    <SDKProvider sdk={sdk}>
      <SlotProvider registry={slots}><SessionView /></SlotProvider>
    </SDKProvider>
  </ThemeProvider>;
}

function SessionView() {
  const { authenticated } = useFaceState();
  const [initial] = useState(() => ({ current: requestedConversation() }));
  useLayoutEffect(() => {
    if (!authenticated) replaceConversationLocation();
  }, [authenticated]);

  if (!authenticated) return <AuthView />;
  return <Workbench requested={initial} />;
}
