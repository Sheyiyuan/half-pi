import { type ToolOutputReference } from "@half-pi/face-web-sdk";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { displayText, ready } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { SafeLogView } from "./SafeLogView";

const unavailable = { expired: "保留期已结束", unavailable: "输出不可读", unsupported: "此输出不支持分页" };

export function ToolOutputPager({ conversationId, output }: { conversationId: string; output: Readonly<ToolOutputReference> }) {
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const pages = Object.values(state.toolOutputPages[output.output_id] ?? {}).filter(page => page !== undefined)
    .sort((a, b) => a.offset - b.offset);
  const last = pages.at(-1);
  const status = output.status === "available" ? last?.status ?? output.status : output.status;
  return <section className="evidence-section">
    {status === "available" ? <>
      {pages.length > 0 && <SafeLogView label="保留输出" text={pages.map(page => page.data ?? "").join("")}
        bytes={last?.total_bytes ?? output.total_bytes} digest={last?.digest ?? output.digest} />}
      {(!last || (!last.eof && last.next_offset > last.offset)) && <button className="button" type="button"
        disabled={operation.busy || !ready(state)} onClick={() => void operation.run(() =>
          sdk.executions.readToolOutput(conversationId, output.output_id, last?.next_offset ?? 0))}>查看更多输出</button>}
    </> : <p className="evidence-caption">{unavailable[status]} · {displayText(output.output_id)}</p>}
    {operation.issue && <p className="form-error" role="status">{operation.issue}</p>}
  </section>;
}
