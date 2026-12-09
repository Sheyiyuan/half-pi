import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { DetailOverlay } from "../../layouts/DetailOverlay";
import { FocusTrap } from "../../layouts/FocusTrap";
import { useFaceState } from "../../sdk/SDKProvider";
import { ApprovalCard } from "../approvals/ApprovalCard";
import { WorkDetail } from "../work/WorkPanel";
import { RunDetail, TaskDetail } from "./ExecutionDetails";
import { ReportDetail } from "./ReportsView";
import { showActivity, type ActivityTarget, type OpenActivity } from "./activityModel";

const titles = { approval: "审批详情", run: "前台执行", task: "后台任务", work: "Work 详情", report: "报告详情" };

interface Location {
  target: ActivityTarget;
  scroll?: { element: HTMLElement; top: number };
  opener?: HTMLElement;
  link?: string;
}

export function useActivityInspector(initialTarget?: ActivityTarget) {
  const [stack, setStack] = useState<Location[]>([]);
  useEffect(() => {
    // An initial drill-down can be inside a modal drawer that must enter the top layer first.
    if (initialTarget) setStack([{ target: initialTarget }]);
  }, [initialTarget]);
  const restore = useRef<Location>(undefined);
  const active = stack.at(-1);
  const open: OpenActivity = (target, trigger) => {
    const activeElement = document.activeElement;
    const opener = trigger ?? (activeElement instanceof HTMLElement ? activeElement : undefined);
    const element = opener?.closest<HTMLElement>("[data-scroll-anchor]");
    setStack(previous => [...previous, {
      target, opener, link: opener?.dataset.activityLink,
      scroll: element ? { element, top: element.scrollTop } : undefined,
    }]);
  };
  function back() {
    restore.current = active;
    setStack(previous => previous.slice(0, -1));
  }
  return { open, back, active, restore };
}

export function ActivityInspector({ navigation, mobile, onOpenConversation }: {
  navigation: ReturnType<typeof useActivityInspector>;
  mobile: boolean;
  onOpenConversation?: (id: string) => void;
}) {
  const state = useFaceState();
  const target = navigation.active?.target;
  const title = target && titles[target.kind];
  const detail = useRef<HTMLDivElement>(null);
  const backButton = useRef<HTMLButtonElement>(null);
  const { back, open, restore } = navigation;

  useLayoutEffect(() => {
    const prior = restore.current;
    restore.current = undefined;
    const pane = prior?.scroll?.element.isConnected ? prior.scroll.element : detail.current;
    if (pane) pane.scrollTop = prior?.scroll?.top ?? 0;
    const restored = prior?.opener?.isConnected ? prior.opener : prior?.link && pane
      ? Array.from(pane.querySelectorAll<HTMLElement>("[data-activity-link]")).find(link => link.dataset.activityLink === prior.link)
      : undefined;
    if (restored) restored.focus({ preventScroll: true });
    else if (prior && pane) pane.focus({ preventScroll: true });
    else if (target?.kind !== "approval") {
      const button = backButton.current ?? detail.current?.closest("[role=dialog]")?.querySelector<HTMLElement>("[data-initial-focus]");
      button?.focus({ preventScroll: true });
    }
  }, [target, restore]);

  if (!target || !title) return null;
  const content = <div className="activity-detail-content" key={JSON.stringify(target)}>
    {!showActivity(state, target.kind) ? <p>当前身份没有查看此详情的权限。</p> : (() => {
      switch (target.kind) {
        case "approval": return <ApprovalCard approvalId={target.id} conversationId={target.conversationId}
          expiredReport={target.expiredApproval} onOpen={onOpenConversation} />;
        case "run": return <RunDetail target={target} />;
        case "task": return <TaskDetail target={target} />;
        case "work": return <WorkDetail target={target} onOpen={open} />;
        case "report": return <ReportDetail target={target} onOpen={open} onOpenConversation={onOpenConversation} />;
      }
    })()}
  </div>;

  if (mobile) return target.kind === "approval"
    ? <FocusTrap label={title} className="bottom-sheet" onClose={back}>
      <div ref={detail} className="detail-scroll" data-scroll-anchor tabIndex={-1}>
        <button type="button" className="button quiet" onClick={back}>关闭审批详情</button>{content}
      </div>
    </FocusTrap>
    : <DetailOverlay title={title} onBack={back} scrollRef={detail}>{content}</DetailOverlay>;
  return <section className="rail-detail" aria-label={title}>
    <header className="panel-header detail-header">
      <button ref={backButton} type="button" className="button quiet" onClick={back}>← 返回</button>
      <h2>{title}</h2>
    </header>
    <div ref={detail} className="panel-body" data-scroll-anchor tabIndex={-1}>{content}</div>
  </section>;
}
