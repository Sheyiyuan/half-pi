import type { ArtifactRef } from "@half-pi/face-web-sdk";
import { createContext, useContext } from "react";

export const ArtifactPreviewContext = createContext<((artifact: ArtifactRef) => void) | null>(null);

export function useArtifactPreview() {
  return useContext(ArtifactPreviewContext);
}
