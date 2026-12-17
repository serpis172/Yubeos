import { type ReactNode } from "react";
import { Card } from "../components";
import styles from "./Dashboard.module.css";

export interface Line { values: number[]; color: string; label?: string }

const W = 300;

/** Responsive SVG line/area chart; all lines share one scale. `max` pins the top (percent charts use 100). */
export function LineChart({ lines, height = 64, max, fill = true, label }: { lines: Line[]; height?: number; max?: number; fill?: boolean; label: string }) {
  const n = Math.max(...lines.map((l) => l.values.length), 0);
  const top = max ?? Math.max(1e-9, ...lines.flatMap((l) => l.values)) * 1.15;
  const x = (i: number, len: number) => (len <= 1 ? W : (i / (len - 1)) * W);
  const y = (v: number) => height - Math.max(0, Math.min(1, v / top)) * (height - 2) - 1;
  return (
    <svg className={styles.chart} viewBox={`0 0 ${W} ${height}`} preserveAspectRatio="none" role="img" aria-label={label} style={{ height }}>
      <line className={styles.gridline} x1="0" x2={W} y1={y(top / 2)} y2={y(top / 2)} />
      {n < 2 && <text className={styles.chartEmpty} x={W / 2} y={height / 2} textAnchor="middle">…</text>}
      {lines.map((l, k) => {
        if (l.values.length < 2) return null;
        const pts = l.values.map((v, i) => `${x(i, l.values.length).toFixed(1)},${y(v).toFixed(1)}`);
        return (
          <g key={k}>
            {fill && <polygon points={`0,${height} ${pts.join(" ")} ${W},${height}`} fill={l.color} opacity="0.16" />}
            <polyline points={pts.join(" ")} fill="none" stroke={l.color} strokeWidth="1.6" vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
          </g>
        );
      })}
    </svg>
  );
}

export const heatColor = (pct: number) => (pct >= 85 ? "var(--y-danger)" : pct >= 60 ? "var(--y-warning)" : "var(--y-accent)");

export interface Segment { label: string; value: number; color: string }

/** Horizontal stacked bar with a legend; `total` is the full width. */
export function StackedBar({ segments, total, format }: { segments: Segment[]; total: number; format: (n: number) => string }) {
  return (
    <div>
      <div className={styles.stack} role="img" aria-label={segments.map((s) => `${s.label} ${format(s.value)}`).join(", ")}>
        {segments.map((s) => <span key={s.label} style={{ width: `${total > 0 ? (s.value / total) * 100 : 0}%`, background: s.color }} />)}
      </div>
      <ul className={styles.legend}>
        {segments.map((s) => (
          <li key={s.label}><i style={{ background: s.color }} />{s.label}<b>{format(s.value)}</b></li>
        ))}
      </ul>
    </div>
  );
}

/** Thin horizontal progress bar. */
export function Bar({ pct, label }: { pct: number; label: string }) {
  const p = Math.max(0, Math.min(100, pct));
  return <div className={styles.bar} role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(p)}><span style={{ width: `${p}%`, background: heatColor(p) }} /></div>;
}

/**
 * Dashboard card wrapper around the shared `Card`: it keeps the dashboard-specific stale dimming and grid layout.
 * The title, subtitle, right slot, heading and surface come from the shared component (A-I19).
 */
export function MetricCard({ title, subtitle, right, stale, children, className }: { title: string; subtitle?: string; right?: ReactNode; stale?: boolean; children: ReactNode; className?: string }) {
  const cls = [styles.card, stale ? styles.stale : "", className ?? ""].filter(Boolean).join(" ");
  return <Card title={title} subtitle={subtitle} right={right} className={cls}>{children}</Card>;
}
