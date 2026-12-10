import { parseArtifactRef, type ArtifactRef, type FaceSDKState } from "@half-pi/face-web-sdk";
import { ArtifactCard } from "@/components/agent/ArtifactCard";
import { displayText } from "../../sdk/presentation";
import { SafeDiffView } from "./SafeDiffView";
import { SafeLogView } from "./SafeLogView";

type Blocks = NonNullable<FaceSDKState["taskResults"][string]>;

export function resultArtifacts(blocks: Blocks | undefined, conversationId: string): ArtifactRef[] {
  const artifacts = new Map<string, ArtifactRef>();
  for (const block of blocks ?? []) {
    if (block.kind !== "artifact" || block.truncated) continue;
    const artifact = parseArtifactRef(block.content);
    if (artifact?.conversation_id === conversationId && !artifacts.has(artifact.artifact_id)) {
      artifacts.set(artifact.artifact_id, artifact);
    }
  }
  return Array.from(artifacts.values());
}

export function ResultBlocks({ blocks, conversationId }: { blocks: Blocks; conversationId: string }) {
  return <>
    {blocks.map((block, index) => {
      if (block.kind === "diff") return <SafeDiffView key={index} {...block} />;
      if (block.kind === "file_list") return <SafeLogView key={index} label={displayText(block.title || "文件列表")}
        text={block.content} bytes={block.bytes} truncated={block.truncated} warnings={block.warnings} />;
    })}
    {resultArtifacts(blocks, conversationId).map(artifact => <ArtifactCard key={artifact.artifact_id} artifact={artifact} />)}
  </>;
}
