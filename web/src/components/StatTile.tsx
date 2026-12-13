import type { ReactNode } from "react";
import styles from "./StatTile.module.css";

export interface StatTileProps {
  label: ReactNode;
  value: ReactNode;
  hint?: ReactNode;
  trend?: "up" | "down" | "flat";
  className?: string;
}

export function StatTile({ label, value, hint, trend, className }: StatTileProps) {
  return (
    <div className={[styles.tile, className ?? ""].filter(Boolean).join(" ")}>
      <span className={styles.label}>{label}</span>
      <span className={styles.value}>{value}</span>
      {(hint || trend) && (
        <span className={styles.foot}>
          {trend && <span className={styles[trend]} aria-hidden="true">{trend === "up" ? "↑" : trend === "down" ? "↓" : "→"}</span>}
          {hint && <span>{hint}</span>}
        </span>
      )}
    </div>
  );
}
