import type { ReactNode } from "react";
import styles from "./Badge.module.css";

export type BadgeTone = "neutral" | "ok" | "warn" | "danger" | "info";

export interface BadgeProps {
  children: ReactNode;
  tone?: BadgeTone;
  className?: string;
}

const toneClass: Record<BadgeTone, string> = {
  neutral: styles.neutral ?? "",
  ok: styles.ok ?? "",
  warn: styles.warn ?? "",
  danger: styles.danger ?? "",
  info: styles.info ?? "",
};

export function Badge({ children, tone = "neutral", className }: BadgeProps) {
  return (
    <span className={[styles.badge, toneClass[tone] ?? "", className ?? ""].filter(Boolean).join(" ")}>
      {children}
    </span>
  );
}
