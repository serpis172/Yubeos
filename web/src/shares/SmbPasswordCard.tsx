import { useId, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useStepUp } from "../auth/StepUp";
import { useT } from "../i18n";
import { ApiError, getSmbUser, setSmbPassword } from "../lib/api";
import styles from "../pages/Page.module.css";

const MIN = 8;

/**
 * Samba does not read /etc/shadow: a user can open an SMB share only after setting an SMB password. It belongs to
 * the signed-in account (the server never accepts a user name) and may differ from the Yubeos password.
 */
export function SmbPasswordCard() {
  const t = useT();
  const uid = useId();
  const stepUp = useStepUp();
  const qc = useQueryClient();
  const status = useQuery({ queryKey: ["smb-user"], queryFn: ({ signal }) => getSmbUser(signal), retry: false });
  const [pw, setPw] = useState("");
  const [again, setAgain] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);

  // 503: this deployment cannot manage SMB accounts (e.g. no helper); say nothing rather than offer a dead form
  if (status.error instanceof ApiError && status.error.status === 503) return null;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(""); setDone(false);
    if (pw.length < MIN) return setError(t("smb.tooShort", { n: MIN }));
    if (pw !== again) return setError(t("smb.mismatch"));
    setBusy(true);
    try {
      await stepUp(() => setSmbPassword(pw));
      setPw(""); setAgain(""); setDone(true);
      await qc.invalidateQueries({ queryKey: ["smb-user"] });
    } catch (err) {
      if (!(err instanceof Error && err.message === "cancelled")) setError(err instanceof ApiError ? err.message : t("smb.failed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className={styles.card} onSubmit={(e) => void submit(e)} aria-labelledby={`${uid}-h`}>
      <h2 id={`${uid}-h`}>{t("smb.title")}</h2>
      <p className={styles.muted}>{t("smb.intro")}</p>
      {status.data && (
        <p className={styles.muted}>
          <span className={`${styles.pill} ${status.data.passwordSet ? styles.ok : styles.warn}`}>
            {status.data.passwordSet ? t("smb.set", { user: status.data.user }) : t("smb.notSet", { user: status.data.user })}
          </span>
        </p>
      )}
      <div className={styles.field}>
        <label htmlFor={`${uid}-p`}>{t("smb.password")}</label>
        <input id={`${uid}-p`} type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)} />
      </div>
      <div className={styles.field}>
        <label htmlFor={`${uid}-a`}>{t("smb.repeat")}</label>
        <input id={`${uid}-a`} type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
      </div>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {done && <p className={styles.notice} role="status">{t("smb.done")}</p>}
      <div><button type="submit" className={styles.button} disabled={busy || !pw}>{busy ? t("smb.saving") : status.data?.passwordSet ? t("smb.change") : t("smb.save")}</button></div>
    </form>
  );
}
