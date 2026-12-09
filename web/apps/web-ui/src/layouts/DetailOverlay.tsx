import { useLayoutEffect, type ReactNode, type Ref } from "react";
import { FocusTrap } from "./FocusTrap";

export function DetailOverlay({ title, onBack, children, scrollRef }: {
  title: string;
  onBack: () => void;
  children: ReactNode;
  scrollRef?: Ref<HTMLDivElement>;
}) {
  return <FocusTrap label={title} onClose={onBack} className="full-detail">
    <header className="panel-header detail-header">
      <button type="button" className="button quiet" data-initial-focus onClick={onBack}>← 返回</button>
      <h2>{title}</h2>
    </header>
    <div ref={scrollRef} className="detail-scroll" data-scroll-anchor tabIndex={-1}>{children}</div>
  </FocusTrap>;
}

export function useDetailAnchor(open: boolean, element?: HTMLElement | null) {
  useLayoutEffect(() => {
    if (!open || !element) return;
    const top = element.scrollTop;
    return () => { element.scrollTop = top; };
  }, [open, element]);
}
