import styles from "./Gauge.module.css";

export interface GaugeProps {
  value: number; // 0..100
  label?: string;
  size?: number;
  className?: string;
}

export function Gauge({ value, label, size = 96, className }: GaugeProps) {
  const v = Math.max(0, Math.min(100, value));
  const r = (size - 12) / 2;
  const c = 2 * Math.PI * r;
  const dash = (v / 100) * c;
  return (
    <div className={[styles.wrap, className ?? ""].filter(Boolean).join(" ")} style={{ width: size, height: size }}>
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} role="img" aria-label={label ?? `${v}%`}>
        <circle cx={size / 2} cy={size / 2} r={r} className={styles.track} strokeWidth={8} fill="none" />
        <circle
          cx={size / 2} cy={size / 2} r={r} className={styles.bar} strokeWidth={8} fill="none"
          strokeDasharray={`${dash} ${c - dash}`} transform={`rotate(-90 ${size / 2} ${size / 2})`}
        />
        <text x="50%" y="50%" textAnchor="middle" dominantBaseline="central" className={styles.text}>{Math.round(v)}%</text>
      </svg>
      {label && <span className={styles.label}>{label}</span>}
    </div>
  );
}
