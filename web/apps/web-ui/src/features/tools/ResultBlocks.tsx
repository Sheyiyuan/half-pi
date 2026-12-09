import type { FaceSDKState } from "@half-pi/face-web-sdk";
import { displayText } from "../../sdk/presentation";
import { SafeDiffView } from "./SafeDiffView";
import { SafeLogView } from "./SafeLogView";

export function ResultBlocks({ blocks }: { blocks: NonNullable<FaceSDKState["taskResults"][string]> }) {
  return <>{blocks.map((block, index) => block.kind === "diff"
    ? <SafeDiffView key={index} {...block} />
    : <SafeLogView key={index} label={displayText(block.title || "文件列表")}
      text={block.content} bytes={block.bytes} truncated={block.truncated} warnings={block.warnings} />)}</>;
}
