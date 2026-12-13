import styles from "./Skeleton.module.css";

/**
 * Placeholder for a card or table that is still loading (docs/ROADMAP.md A-16). It reserves the same height as the
 * content, so a slow page shows its structure instead of an empty area that jumps when the data arrives. The label is
 * for screen readers only: sighted users see the bars, assistive technology hears "Loading…".
 */
export function Skeleton({ lines = 3, label, tall }: { lines?: number; label: string; tall?: boolean }) {
  return (
    <div className={tall ? `${styles.block} ${styles.tall}` : styles.block} role="status" aria-busy="true">
      <span className={styles.srOnly}>{label}</span>
      {Array.from({ length: lines }, (_, i) => (
        <span key={i} className={styles.bar} style={{ width: `${88 - (i % 3) * 14}%` }} aria-hidden="true" />
      ))}
    </div>
  );
}

/** Row-shaped placeholder for a table body: `rows` lines, each with `cols` cells. */
export function SkeletonTable({ rows = 5, cols = 4, label }: { rows?: number; cols?: number; label: string }) {
  return (
    <div className={styles.block} role="status" aria-busy="true">
      <span className={styles.srOnly}>{label}</span>
      <div className={styles.table} aria-hidden="true" style={{ gridTemplateColumns: `repeat(${cols}, 1fr)` }}>
        {Array.from({ length: rows * cols }, (_, i) => (
          <span key={i} className={styles.cell} style={{ width: `${60 + (i % 4) * 10}%` }} />
        ))}
      </div>
    </div>
  );
}
