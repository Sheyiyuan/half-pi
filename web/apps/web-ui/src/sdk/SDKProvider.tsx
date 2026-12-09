import { createContext, useContext, useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { createFaceWebSDK, type FaceWebSDK } from "@half-pi/face-web-sdk";

const SDKContext = createContext<FaceWebSDK | null>(null);

export function SDKProvider({ sdk: supplied, children }: { sdk?: FaceWebSDK; children: ReactNode }) {
  const [owned, setOwned] = useState<FaceWebSDK>();
  useEffect(() => {
    if (supplied) return;
    const sdk = createFaceWebSDK();
    setOwned(sdk);
    return () => sdk.dispose();
  }, [supplied]);

  const sdk = supplied ?? owned;
  return sdk ? <SDKContext.Provider key={sdk.getState().tabId} value={sdk}>{children}</SDKContext.Provider> : null;
}

export function useSDK() {
  const sdk = useContext(SDKContext);
  if (!sdk) throw new Error("SDKProvider is required");
  return sdk;
}

export function useFaceState() {
  const sdk = useSDK();
  return useSyncExternalStore(sdk.subscribe, sdk.getState);
}
