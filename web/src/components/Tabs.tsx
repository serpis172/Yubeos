import { useState } from "react";
import type { ReactNode } from "react";
import styles from "./Tabs.module.css";

export interface TabItem {
  id: string;
  label: ReactNode;
  content: ReactNode;
  disabled?: boolean;
}

export interface TabsProps {
  items: TabItem[];
  defaultId?: string;
  value?: string;
  onChange?: (id: string) => void;
  ariaLabel?: string;
  className?: string;
}

export function Tabs({ items, defaultId, value, onChange, ariaLabel = "Tabs", className }: TabsProps) {
  const [internal, setInternal] = useState(defaultId ?? items[0]?.id);
  const active = value ?? internal;
  const setActive = (id: string) => { if (onChange) onChange(id); else setInternal(id); };

  return (
    <div className={[styles.wrap, className ?? ""].filter(Boolean).join(" ")}>
      <div role="tablist" aria-label={ariaLabel} className={styles.list}>
        {items.map((it) => (
          <button
            key={it.id}
            role="tab"
            aria-selected={active === it.id}
            disabled={it.disabled}
            className={[styles.tab, active === it.id ? styles.active : ""].filter(Boolean).join(" ")}
            onClick={() => setActive(it.id)}
          >
            {it.label}
          </button>
        ))}
      </div>
      <div role="tabpanel" className={styles.panel}>
        {items.find((i) => i.id === active)?.content}
      </div>
    </div>
  );
}
