import type { ReactNode } from "react";
import styles from "./Card.module.css";

/** A surface card. Tokens only; no page-specific layout. */
export interface CardProps {
  children: ReactNode;
  /** Optional title rendered as a heading. */
  title?: ReactNode;
  /** Optional subtitle under the title. */
  subtitle?: ReactNode;
  /** Optional slot at the right of the header (actions, badges). */
  right?: ReactNode;
  /** Tighter padding for dense lists. */
  compact?: boolean;
  className?: string;
  as?: "section" | "article" | "div";
}

export function Card({ children, title, subtitle, right, compact, className, as = "section" }: CardProps) {
  const Tag = as;
  return (
    <Tag className={[styles.card, compact ? styles.compact : "", className ?? ""].filter(Boolean).join(" ")}>
      {(title || subtitle || right) && (
        <header className={styles.head}>
          <div>
            {title && <h3 className={styles.title}>{title}</h3>}
            {subtitle && <p className={styles.subtitle}>{subtitle}</p>}
          </div>
          {right}
        </header>
      )}
      <div className={styles.body}>{children}</div>
    </Tag>
  );
}
