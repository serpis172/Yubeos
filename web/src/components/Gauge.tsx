import type { ReactNode } from "react";
import styles from "./Gauge.module.css";

export interface GaugeProps {
  value: number; // 0..max (default 0..100)
  max?: number;
  label?: string;
  size?: number;
  className?: string;
  /** Text inside the ring; defaults to the rounded percentage. */
  children?: ReactNode;
}

export function Gauge({ value, max = 100, label, size = 96, className, children }: GaugeProps) {
  const top = max > 0 ? max : 100;
  const v = Math.max(0, Math.min(top, value));
  const r = (size - 12) / 2;
  const c = 2 * Math.PI * r;
  const dash = (v / top) * c;
  return (
    <div
      className={[styles.wrap, className ?? ""].filter(Boolean).join(" ")}
      style={{ width: size, height: size }}
      role="meter"
      aria-label={label ?? `${Math.round(v)}%`}
      aria-valuemin={0}
      aria-valuemax={top}
      aria-valuenow={Math.round(v)}
    >
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} aria-hidden="true">
        <circle cx={size / 2} cy={size / 2} r={r} className={styles.track} strokeWidth={8} fill="none" />
        <circle
          cx={size / 2} cy={size / 2} r={r} className={styles.bar} strokeWidth={8} fill="none"
          strokeDasharray={`${dash} ${c - dash}`} transform={`rotate(-90 ${size / 2} ${size / 2})`}
        />
        <text x="50%" y="50%" textAnchor="middle" dominantBaseline="central" className={styles.text}>{children ?? `${Math.round(v)}%`}</text>
      </svg>
      {label && <span className={styles.label}>{label}</span>}
    </div>
  );
}
