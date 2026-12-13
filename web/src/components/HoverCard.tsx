import { useState } from "react";
import type { ReactNode } from "react";
import styles from "./HoverCard.module.css";

export interface HoverCardProps {
  trigger: ReactNode;
  content: ReactNode;
}

export function HoverCard({ trigger, content }: HoverCardProps) {
  const [open, setOpen] = useState(false);
  return (
    <span
      className={styles.wrap}
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
      onFocus={() => setOpen(true)}
      onBlur={() => setOpen(false)}
    >
      {trigger}
      {open && <div className={styles.card}>{content}</div>}
    </span>
  );
}
