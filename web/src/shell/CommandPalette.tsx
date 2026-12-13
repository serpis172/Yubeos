import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useT, type Key } from "../i18n";
import { useFocusTrap } from "../lib/useFocusTrap";
import type { NavItem } from "./nav";
import { Icon } from "./Icon";
import styles from "./Shell.module.css";

interface Props {
  /** Items the account may open: the same list the sidebar renders. */
  items: NavItem[];
  open: boolean;
  onClose: () => void;
}

/**
 * Keyboard-first navigation (Ctrl/Cmd-K). It only lists pages the sidebar already shows, so the access model stays in
 * one place; the API refuses a hidden page anyway.
 */
export function CommandPalette({ items, open, onClose }: Props) {
  const t = useT();
  const navigate = useNavigate();
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return items;
    return items.filter((item) => `${t(`nav.${item.id}` as Key)} ${item.to}`.toLowerCase().includes(needle));
  }, [items, query, t]);

  useEffect(() => {
    if (open) input.current?.focus();
  }, [open]);

  // The highlighted row is derived: a shorter list never points past its end.
  const current = filtered.length === 0 ? 0 : Math.min(active, filtered.length - 1);
  const reset = () => { setQuery(""); setActive(0); };
  const trap = useFocusTrap<HTMLDivElement>(open);

  if (!open) return null;

  const choose = (item: NavItem | undefined) => {
    if (!item) return;
    reset();
    onClose();
    navigate(item.to);
  };

  return (
    <div className={styles.paletteBackdrop}>
      <div ref={trap} tabIndex={-1} className={styles.palette} role="dialog" aria-modal="true" aria-label={t("shell.palette")}>
        <input
          ref={input}
          className={styles.paletteInput}
          type="text"
          value={query}
          placeholder={t("shell.paletteHint")}
          aria-label={t("shell.palette")}
          onChange={(e) => { setQuery(e.target.value); setActive(0); }}
          onKeyDown={(e) => {
            if (e.key === "Escape") { reset(); onClose(); return; }
            if (e.key === "ArrowDown") { e.preventDefault(); setActive((i) => Math.min(i + 1, filtered.length - 1)); }
            if (e.key === "ArrowUp") { e.preventDefault(); setActive((i) => Math.max(i - 1, 0)); }
            if (e.key === "Enter") { e.preventDefault(); choose(filtered[current]); }
          }}
        />
        <ul className={styles.paletteList}>
          {filtered.map((item, i) => (
            <li key={item.id}>
              <button
                type="button"
                className={`${styles.paletteItem} ${i === current ? styles.paletteActive : ""}`}
                onMouseEnter={() => setActive(i)}
                onClick={() => choose(item)}
              >
                <Icon name={item.icon} />
                <span>{t(`nav.${item.id}` as Key)}</span>
                <span className={styles.palettePath}>{item.to}</span>
              </button>
            </li>
          ))}
          {filtered.length === 0 && <li className={styles.paletteEmpty}>{t("shell.paletteEmpty")}</li>}
        </ul>
      </div>
    </div>
  );
}
