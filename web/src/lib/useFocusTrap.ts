import { useEffect, useRef, type RefObject } from "react";

/** Everything a keyboard user can reach inside a dialog. */
const FOCUSABLE = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  '[tabindex]:not([tabindex="-1"])',
].join(",");

/**
 * Keeps the keyboard inside an open dialog (docs/ROADMAP.md A-17). Tab and Shift+Tab wrap around the focusable
 * elements of the dialog instead of walking into the page behind it, the first control takes the focus when the dialog
 * opens, and the element that opened it gets the focus back when the dialog closes. `onEscape` is optional: a dialog
 * that cannot be dismissed with Escape (the step-up challenge, where the only ways out are the buttons) leaves it out.
 */
export function useFocusTrap<T extends HTMLElement>(open: boolean, onEscape?: () => void): RefObject<T | null> {
  const ref = useRef<T>(null);
  const escape = useRef(onEscape);

  useEffect(() => {
    escape.current = onEscape;
  });

  useEffect(() => {
    if (!open) return;
    const node = ref.current;
    if (!node) return;
    const returnTo = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    // `display: none` and a hidden ancestor are the two cases that matter; this works in jsdom too, where every
    // element reports an empty client rect and a real visibility check would leave the list empty.
    const visible = (el: HTMLElement) => !el.closest("[hidden], [aria-hidden='true']") && getComputedStyle(el).display !== "none" && getComputedStyle(el).visibility !== "hidden";
    const focusable = () => Array.from(node.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(visible);

    (focusable()[0] ?? node).focus();

    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && escape.current) {
        e.stopPropagation();
        escape.current();
        return;
      }
      if (e.key !== "Tab") return;
      const list = focusable();
      if (list.length === 0) {
        e.preventDefault();
        node.focus();
        return;
      }
      const first = list.at(0);
      const last = list.at(-1);
      if (!first || !last) return;
      const current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const inside = current !== null && node.contains(current);
      if (e.shiftKey && (!inside || current === first)) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && (!inside || current === last)) {
        e.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      returnTo?.focus();
    };
  }, [open]);

  return ref;
}
