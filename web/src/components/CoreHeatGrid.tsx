import styles from "./CoreHeatGrid.module.css";

export interface CoreHeatGridProps {
  values: number[]; // 0..100
  columns?: number;
  className?: string;
}

function tone(v: number): string {
  if (v >= 85) return styles.hot ?? "";
  if (v >= 60) return styles.warm ?? "";
  if (v >= 30) return styles.mid ?? "";
  return styles.cool ?? "";
}

export function CoreHeatGrid({ values, columns = 8, className }: CoreHeatGridProps) {
  return (
    <div className={[styles.grid, className ?? ""].filter(Boolean).join(" ")} style={{ gridTemplateColumns: `repeat(${columns}, 1fr)` }}>
      {values.map((v, i) => (
        <div key={i} className={[styles.cell, tone(v)].join(" ")} title={`${v}%`}>
          {Math.round(v)}
        </div>
      ))}
    </div>
  );
}
