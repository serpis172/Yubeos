import styles from "./Sparkline.module.css";

export interface SparklineProps {
  values: number[];
  width?: number;
  height?: number;
  color?: string;
  className?: string;
  ariaLabel?: string;
}

export function Sparkline({ values, width = 120, height = 32, color = "var(--y-accent)", className, ariaLabel }: SparklineProps) {
  if (values.length < 2) return <svg width={width} height={height} className={className} aria-hidden="true" />;
  const min = Math.min(...values);
  const max = Math.max(...values);
  const range = max - min || 1;
  const step = width / (values.length - 1);
  const pts = values.map((v, i) => `${i * step},${height - ((v - min) / range) * (height - 4) - 2}`).join(" ");
  return (
    <svg width={width} height={height} className={[styles.svg, className ?? ""].filter(Boolean).join(" ")} role="img" aria-label={ariaLabel}>
      <polyline points={pts} fill="none" stroke={color} strokeWidth={1.5} strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  );
}
// Alias matching the inventory name.
export { Sparkline as TimeChart };
