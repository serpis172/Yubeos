import styles from "./CoreHeatGrid.module.css";

export interface CoreHeatGridProps {
  values: number[]; // 0..100
  columns?: number;
  /** Accessible name of the grid; when set the grid is announced as one image. */
  label?: string;
  /** Optional per-cell tooltip text (default: "<value>%"). */
  titles?: string[];
  className?: string;
}

function tone(v: number): string {
  if (v >= 85) return styles.hot ?? "";
  if (v >= 60) return styles.warm ?? "";
  if (v >= 30) return styles.mid ?? "";
  return styles.cool ?? "";
}

export function CoreHeatGrid({ values, columns = 8, label, titles, className }: CoreHeatGridProps) {
  const cols = Math.max(1, columns);
  return (
    <div
      className={[styles.grid, className ?? ""].filter(Boolean).join(" ")}
      style={{ gridTemplateColumns: `repeat(${cols}, 1fr)` }}
      role={label ? "img" : undefined}
      aria-label={label}
    >
      {values.map((v, i) => (
        <div key={i} className={[styles.cell, tone(v)].join(" ")} title={titles?.[i] ?? `${Math.round(v)}%`}>
          {Math.round(v)}
        </div>
      ))}
    </div>
  );
}
