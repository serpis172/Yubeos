import type { CSSProperties, ReactNode } from "react";
import styles from "./Field.module.css";

export interface FieldProps {
  label: ReactNode;
  children: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  className?: string;
  htmlFor?: string;
  style?: CSSProperties;
}

export function Field({ label, children, hint, error, className, htmlFor, style }: FieldProps) {
  return (
    <label className={[styles.field, className ?? ""].filter(Boolean).join(" ")} htmlFor={htmlFor} style={style}>
      <span className={styles.label}>{label}</span>
      {children}
      {hint && !error && <span className={styles.hint}>{hint}</span>}
      {error && <span className={styles.error} role="alert">{error}</span>}
    </label>
  );
}
