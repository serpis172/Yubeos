import type { ReactNode } from "react";
import styles from "./TreeRow.module.css";

export interface TreeRowProps {
  depth?: number;
  expanded?: boolean;
  onToggle?: () => void;
  children: ReactNode;
  className?: string;
}

export function TreeRow({ depth = 0, expanded, onToggle, children, className }: TreeRowProps) {
  return (
    <div className={[styles.row, className ?? ""].filter(Boolean).join(" ")} style={{ paddingLeft: depth * 16 }}>
      {onToggle && (
        <button type="button" className={styles.toggle} onClick={onToggle} aria-expanded={expanded}>
          {expanded ? "▾" : "▸"}
        </button>
      )}
      <div className={styles.content}>{children}</div>
    </div>
  );
}
