import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import styles from "./Menu.module.css";

export interface MenuEntry {
  label: string;
  onSelect?: () => void;
  /** Renders the entry as a link instead of a button (a direct download, for example). */
  href?: string;
  disabled?: boolean;
  danger?: boolean;
}

export interface MenuProps {
  /** Visible trigger text and the menu's accessible name, e.g. "Actions". */
  label: string;
  entries: MenuEntry[];
  /** Extra context for the accessible name, e.g. the row name: "Actions: report.txt". */
  context?: string;
}

/**
 * A labelled overflow menu (docs/UI-DESIGN.md §3, ROADMAP A-E10): a text button opens a list of named actions in a
 * portal, so a table cell does not clip it. Arrow keys move, Home/End jump, Escape closes and gives the focus back to
 * the trigger, and Tab closes it. Every entry is a 34 px target with visible text.
 */
export function Menu({ label, entries, context }: MenuProps) {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<{ top: number; right: number }>({ top: 0, right: 0 });
  const wrapRef = useRef<HTMLSpanElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);

  const name = context ? `${label}: ${context}` : label;

  const focusable = (): HTMLElement[] =>
    panelRef.current
      ? Array.from(panelRef.current.querySelectorAll<HTMLElement>('[role="menuitem"]:not([disabled]):not([aria-disabled="true"])'))
      : [];

  const close = (restoreFocus: boolean) => {
    setOpen(false);
    if (restoreFocus) triggerRef.current?.focus({ preventScroll: true });
  };

  const openAt = () => {
    const r = triggerRef.current?.getBoundingClientRect();
    if (!r) return;
    const height = entries.length * 38 + 12;
    const below = r.bottom + 4;
    const top = below + height > window.innerHeight && r.top - height - 4 > 0 ? r.top - height - 4 : below;
    setPos({ top, right: Math.max(8, window.innerWidth - r.right) });
    setOpen(true);
  };

  useEffect(() => {
    if (!open) return;
    const panel = panelRef.current;
    panel?.querySelector<HTMLElement>('[role="menuitem"]:not([disabled]):not([aria-disabled="true"])')?.focus({ preventScroll: true });
    const onPointer = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (target && (wrapRef.current?.contains(target) || panel?.contains(target))) return;
      setOpen(false);
    };
    const dismiss = () => setOpen(false);
    document.addEventListener("pointerdown", onPointer);
    window.addEventListener("resize", dismiss);
    // Wheel and touch dismiss a fixed panel on a real scroll; a `scroll` event would also fire when focusing the
    // trigger inside a horizontally scrolled table and close the menu in the same click.
    window.addEventListener("wheel", dismiss, { passive: true });
    window.addEventListener("touchmove", dismiss, { passive: true });
    return () => {
      document.removeEventListener("pointerdown", onPointer);
      window.removeEventListener("resize", dismiss);
      window.removeEventListener("wheel", dismiss);
      window.removeEventListener("touchmove", dismiss);
    };
  }, [open]);

  const activate = (entry: MenuEntry) => {
    if (entry.disabled) return;
    // Focus goes back to the trigger first: a dialog opened by the action then records it as its opener.
    close(!entry.href);
    entry.onSelect?.();
  };

  const onMenuKey = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const list = focusable();
    const current = list.indexOf(document.activeElement as HTMLElement);
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        if (list.length) list[(current + 1) % list.length]?.focus({ preventScroll: true });
        break;
      case "ArrowUp":
        e.preventDefault();
        if (list.length) list[(current - 1 + list.length) % list.length]?.focus({ preventScroll: true });
        break;
      case "Home":
        e.preventDefault();
        list[0]?.focus({ preventScroll: true });
        break;
      case "End":
        e.preventDefault();
        list[list.length - 1]?.focus({ preventScroll: true });
        break;
      case "Escape":
      case "PageDown":
      case "PageUp":
        e.preventDefault();
        close(true);
        break;
      case "Tab":
        e.preventDefault();
        close(true);
        break;
      default:
        break;
    }
  };

  return (
    <span ref={wrapRef} className={styles.wrap}>
      <button
        ref={triggerRef}
        type="button"
        className={styles.trigger}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={name}
        onClick={() => (open ? close(false) : openAt())}
        onKeyDown={(e) => {
          if ((e.key === "ArrowDown" || e.key === "ArrowUp") && !open) {
            e.preventDefault();
            openAt();
          }
        }}
      >
        {label}
        <span aria-hidden="true" className={styles.caret}>▾</span>
      </button>
      {open && createPortal(
        <div
          ref={panelRef}
          role="menu"
          aria-label={name}
          tabIndex={-1}
          className={styles.panel}
          style={{ top: pos.top, right: pos.right }}
          onKeyDown={onMenuKey}
          onBlur={(e) => {
            const next = e.relatedTarget as Node | null;
            // A null target is the browser dropping focus (a scroll in progress, for example): keep the menu open,
            // and close it on a real focus move or on the pointerdown outside.
            if (!next || panelRef.current?.contains(next) || wrapRef.current?.contains(next)) return;
            setOpen(false);
          }}
        >
          {entries.map((entry) =>
            entry.href && !entry.disabled ? (
              <a
                key={entry.label}
                role="menuitem"
                className={[styles.item, entry.danger ? styles.danger : ""].filter(Boolean).join(" ")}
                href={entry.href}
                onClick={() => activate(entry)}
              >
                {entry.label}
              </a>
            ) : (
              <button
                key={entry.label}
                type="button"
                role="menuitem"
                className={[styles.item, entry.danger ? styles.danger : ""].filter(Boolean).join(" ")}
                disabled={entry.disabled}
                onClick={() => activate(entry)}
              >
                {entry.label}
              </button>
            ),
          )}
        </div>,
        document.body,
      )}
    </span>
  );
}
