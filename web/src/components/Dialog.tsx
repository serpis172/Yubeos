import { useEffect } from "react";
import type { ReactNode } from "react";
import { useFocusTrap } from "../lib/useFocusTrap";
import styles from "./Dialog.module.css";

export interface DialogProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  /** Replaces the default heading row: a dialog with its own toolbar keeps it. */
  header?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  ariaLabel?: string;
  /** Class for the panel, after the default one. Use it to size the panel. */
  className?: string;
  bodyClassName?: string;
  backdropClassName?: string;
  /** `top` opens the panel near the top of the viewport, which is where a command palette belongs. */
  placement?: "center" | "top";
  /** No padding, no max size, and no body wrapper: the caller brings the whole panel layout. */
  bare?: boolean;
}

/**
 * The one modal shell (docs/UI-DESIGN.md §3): backdrop, Escape, a click outside and the focus trap live here, so a page
 * declares only its content. It renders nothing while it is closed.
 */
export function Dialog({
  open, onClose, title, header, children, footer, ariaLabel, className, bodyClassName, backdropClassName,
  placement = "center", bare = false,
}: DialogProps) {
  const trap = useFocusTrap<HTMLDivElement>(open);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;
  const backdrop = [styles.backdrop, placement === "top" ? styles.top : "", backdropClassName ?? ""].filter(Boolean).join(" ");
  const panel = [styles.panel, bare ? styles.bare : "", className ?? ""].filter(Boolean).join(" ");
  return (
    <div
      className={backdrop}
      role="presentation"
      onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}
    >
      <div
        ref={trap}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={ariaLabel ?? (typeof title === "string" ? title : undefined)}
        className={panel}
      >
        {header ?? (title && <div className={styles.head}><strong>{title}</strong></div>)}
        {bare ? children : <div className={bodyClassName ?? styles.body}>{children}</div>}
        {footer && <div className={styles.footer}>{footer}</div>}
      </div>
    </div>
  );
}
