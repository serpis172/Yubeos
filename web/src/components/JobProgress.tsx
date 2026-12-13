import styles from "./JobProgress.module.css";

export interface JobProgressProps {
  value: number; // 0..100
  label?: string;
  className?: string;
}

export function JobProgress({ value, label, className }: JobProgressProps) {
  const v = Math.max(0, Math.min(100, value));
  return (
    <div className={[styles.wrap, className ?? ""].filter(Boolean).join(" ")}>
      {label && <span className={styles.label}>{label}</span>}
      <div className={styles.track} role="progressbar" aria-valuenow={v} aria-valuemin={0} aria-valuemax={100}>
        <div className={styles.bar} style={{ width: `${v}%` }} />
      </div>
    </div>
  );
}
