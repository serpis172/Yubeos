import { useT } from "../i18n";
import styles from "./LoadError.module.css";

/**
 * One error line per card (A-16): the message the page already shows, plus a retry that runs the same query again.
 * Without `onRetry` it is just the line, so a caller can keep the old behaviour for a failed mutation.
 */
export function LoadError({ message, onRetry }: { message: string; onRetry?: () => void }) {
  const t = useT();
  return (
    <p className={styles.error} role="alert">
      <span className={styles.text}>{message}</span>
      {onRetry && (
        <button type="button" className={styles.retry} onClick={onRetry}>{t("load.retry")}</button>
      )}
    </p>
  );
}
