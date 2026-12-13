import { useState } from "react";
import type { ReactNode } from "react";
import { Dialog } from "./Dialog";
import styles from "./ConfirmDialog.module.css";

export interface ConfirmDialogProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  message?: ReactNode;
  /** When set, the user must type this value to enable confirm. */
  confirmText?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  onConfirm: () => void | Promise<void>;
}

export function ConfirmDialog({
  open, onClose, title, message, confirmText, confirmLabel = "Confirm", cancelLabel = "Cancel",
  danger, onConfirm,
}: ConfirmDialogProps) {
  const [value, setValue] = useState("");
  const ok = confirmText ? value === confirmText : true;
  return (
    <Dialog open={open} onClose={onClose} title={title} footer={
      <>
        <button type="button" className={styles.secondary} onClick={onClose}>{cancelLabel}</button>
        <button
          type="button"
          className={danger ? styles.danger : styles.primary}
          disabled={!ok}
          onClick={() => { void onConfirm(); }}
        >
          {confirmLabel}
        </button>
      </>
    }>
      {message && <p className={styles.message}>{message}</p>}
      {confirmText && (
        <label className={styles.field}>
          <span>{`Type "${confirmText}" to confirm`}</span>
          <input value={value} onChange={(e) => setValue(e.target.value)} />
        </label>
      )}
    </Dialog>
  );
}
