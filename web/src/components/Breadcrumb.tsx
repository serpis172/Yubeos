import type { ReactNode } from "react";
import styles from "./Breadcrumb.module.css";

export interface BreadcrumbItem {
  label: ReactNode;
  onClick?: () => void;
}

export interface BreadcrumbProps {
  items: BreadcrumbItem[];
  separator?: ReactNode;
  ariaLabel?: string;
  className?: string;
}

export function Breadcrumb({ items, separator = "/", ariaLabel = "Breadcrumb", className }: BreadcrumbProps) {
  return (
    <nav aria-label={ariaLabel} className={[styles.nav, className ?? ""].filter(Boolean).join(" ")}>
      {items.map((it, i) => (
        <span key={i} className={styles.segment}>
          {i > 0 && <span className={styles.sep} aria-hidden="true">{separator}</span>}
          {it.onClick ? (
            <button type="button" className={styles.crumb} onClick={it.onClick}>{it.label}</button>
          ) : (
            <span className={styles.current}>{it.label}</span>
          )}
        </span>
      ))}
    </nav>
  );
}
