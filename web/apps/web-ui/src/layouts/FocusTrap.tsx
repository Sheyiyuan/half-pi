import { useLayoutEffect, useRef, type CSSProperties, type ReactNode } from "react";

export function FocusTrap({ label, onClose, children, className, style }: {
  label: string;
  onClose: () => void;
  children: ReactNode;
  className: string;
  style?: CSSProperties;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    const returnFocus = document.activeElement;
    element.showModal();
    element.querySelector<HTMLElement>("[data-initial-focus]")?.focus({ preventScroll: true });
    return () => {
      element.close();
      if (returnFocus instanceof HTMLElement && returnFocus.isConnected) returnFocus.focus({ preventScroll: true });
    };
  }, []);
  return <dialog ref={dialog} aria-label={label} className={className} style={style}
    onCancel={event => { event.preventDefault(); onClose(); }}
    onClick={event => { if (event.target === event.currentTarget) onClose(); }}>
    <div className="dialog-content">{children}</div>
  </dialog>;
}
