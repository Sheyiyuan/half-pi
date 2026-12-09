import { useEffect, useState } from "react";

function viewport(baseline = window.innerHeight) {
  const width = window.innerWidth;
  const layout = width >= 1200 ? "wide" : width >= 768 ? "medium" : "mobile";
  const visual = window.visualViewport;
  const height = Math.round(visual ? visual.height : window.innerHeight);
  const top = Math.round(visual?.offsetTop ?? 0);
  const editing = document.activeElement instanceof HTMLElement &&
    document.activeElement.matches("textarea, input:not([type=button]), [contenteditable=true]");
  const keyboard = layout === "mobile" && editing && visual && visual.scale <= 1.05 &&
    Math.max(window.innerHeight, baseline) - height > 120;
  return { layout, keyboard: Boolean(keyboard), height, top } as const;
}

export function useViewportLayout() {
  const [state, setState] = useState(viewport);
  useEffect(() => {
    const visual = window.visualViewport;
    let width = window.innerWidth;
    let baseline = window.innerHeight;
    const update = () => {
      if (width !== window.innerWidth) {
        width = window.innerWidth;
        baseline = window.innerHeight;
      }
      const next = viewport(baseline);
      if (!next.keyboard) baseline = Math.max(baseline, window.innerHeight);
      setState(previous => previous.layout === next.layout && previous.keyboard === next.keyboard &&
        previous.height === next.height && previous.top === next.top ? previous : next);
    };
    window.addEventListener("resize", update);
    document.addEventListener("focusin", update);
    document.addEventListener("focusout", update);
    visual?.addEventListener("resize", update);
    visual?.addEventListener("scroll", update);
    return () => {
      window.removeEventListener("resize", update);
      document.removeEventListener("focusin", update);
      document.removeEventListener("focusout", update);
      visual?.removeEventListener("resize", update);
      visual?.removeEventListener("scroll", update);
    };
  }, []);
  return state;
}
