import { useState } from "react";
import { FocusTrap } from "../../layouts/FocusTrap";
import { HandsView } from "./HandsView";

export function HandPickerSheet({ mobile, anchor, onClose }: {
  mobile: boolean;
  anchor: HTMLElement | null;
  onClose: () => void;
}) {
  const [browse, setBrowse] = useState(false);
  const bounds = anchor?.getBoundingClientRect();
  return <FocusTrap label="切换设备" onClose={onClose} className={mobile ? "bottom-sheet" : "hand-popover"}
    style={mobile || !bounds ? undefined : { top: bounds.bottom + 6, right: Math.max(12, window.innerWidth - bounds.right) }}>
    <HandsView picker={!browse} onClose={onClose} onBrowse={!mobile && !browse ? () => setBrowse(true) : undefined} />
  </FocusTrap>;
}
