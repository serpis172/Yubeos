import type { ReactNode } from "react";
import styles from "./StatTile.module.css";

export interface StatTileProps {
  label: ReactNode;
  value: ReactNode;
  hint?: ReactNode;
  trend?: "up" | "down" | "flat";
  /** Inline label/value pair without the tile surface (inside cards that already have a panel). */
  plain?: boolean;
  className?: string;
}

export function StatTile({ label, value, hint, trend, plain, className }: StatTileProps) {
  return (
    <div className={[styles.tile, plain ? styles.plain : "", className ?? ""].filter(Boolean).join(" ")}>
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
