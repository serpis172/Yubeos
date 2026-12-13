import { useEffect } from "react";
import type { ReactNode } from "react";
import { useFocusTrap } from "../lib/useFocusTrap";
import styles from "./Drawer.module.css";

export interface DrawerProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  children: ReactNode;
  side?: "left" | "right";
  width?: number;
}

export function Drawer({ open, onClose, title, children, side = "right", width = 360 }: DrawerProps) {
  const trap = useFocusTrap<HTMLDivElement>(open);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);
  if (!open) return null;
  return (
    <div className={styles.backdrop} role="presentation" onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div
        ref={trap}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={typeof title === "string" ? title : undefined}
        className={[styles.panel, side === "left" ? styles.left : styles.right].join(" ")}
        style={{ width }}
      >
        {title && <div className={styles.head}><strong>{title}</strong></div>}
        <div className={styles.body}>{children}</div>
      </div>
    </div>
  );
}
