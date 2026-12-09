import { createContext, useContext, useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from "react";
import { createFaceWebSDK, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { clearSavedCredentials, isCredentialInvalidCode } from "./credentialStorage";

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
  const contextSDK = useMemo<FaceWebSDK | null>(() => sdk ? {
    ...sdk,
    disconnect: async () => {
      clearSavedCredentials();
      return sdk.disconnect();
    },
  } : null, [sdk]);

  useEffect(() => {
    if (!sdk) return;
    const checkInvalidation = () => {
      const state = sdk.getState();
      if (!state.authenticated && isCredentialInvalidCode(state.notice?.code)) clearSavedCredentials();
    };
    checkInvalidation();
    return sdk.subscribe(checkInvalidation);
  }, [sdk]);

  return contextSDK ? <SDKContext.Provider key={contextSDK.getState().tabId} value={contextSDK}>{children}</SDKContext.Provider> : null;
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
