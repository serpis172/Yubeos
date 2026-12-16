import { useEffect, useId, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { setupPassword } from "../lib/client";
import { useT } from "../i18n";
import { Field } from "../components";
import { authErrorMessage } from "./messages";
import styles from "./Auth.module.css";

const MIN_LENGTH = 12;

/** Consumes a one-time setup link: /setup?token=… . The token is removed from the address bar immediately. */
export function SetupPage() {
  const [token] = useState(() => new URLSearchParams(window.location.search).get("token") ?? "");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);
  const uid = useId();
  const t = useT();

  useEffect(() => {
    if (window.location.search) window.history.replaceState(null, "", window.location.pathname);
  }, []);
  useEffect(() => { document.title = `${t("setup.title")} · Yubeos`; }, [t]);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (password.length < MIN_LENGTH) return setError(t("setup.tooShort", { n: MIN_LENGTH }));
    if (password !== confirm) return setError(t("setup.mismatch"));
    setBusy(true);
    setError("");
    try {
      await setupPassword(token, password);
      setDone(true);
    } catch (err) {
      setError(authErrorMessage(err));
    } finally {
      setBusy(false);
      setPassword("");
      setConfirm("");
    }
  }

  return (
    <main className={styles.page}>
      <form className={styles.card} onSubmit={onSubmit} noValidate>
        <div className={styles.brand}><span className={styles.logo} aria-hidden="true">Y</span>Yubeos</div>
        <h1>{t("setup.title")}</h1>
        {done ? (
          <>
            <p className={`${styles.error} ${styles.ok}`} role="status">{t("setup.done")}</p>
            <Link className={styles.link} to="/">{t("setup.goSignIn")}</Link>
          </>
        ) : !token ? (
          <p className={styles.error} role="alert">{t("setup.needsLink")} <code>yubeosctl user add</code>.</p>
        ) : (
          <>
            <p className={styles.hint}>{t("setup.hint", { n: MIN_LENGTH })}</p>
            <div role="alert" aria-live="assertive">{error && <p className={styles.error}>{error}</p>}</div>
            <Field className={styles.field} label={t("setup.newPassword")} htmlFor={`${uid}-n`}>
              <input id={`${uid}-n`} type="password" autoComplete="new-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
            <Field className={styles.field} label={t("setup.repeatPassword")} htmlFor={`${uid}-c`}>
              <input id={`${uid}-c`} type="password" autoComplete="new-password" required value={confirm} onChange={(e) => setConfirm(e.target.value)} />
            </Field>
            <button className={styles.button} type="submit" disabled={busy || !password || !confirm}>{busy ? t("setup.saving") : t("setup.save")}</button>
          </>
        )}
      </form>
    </main>
  );
}
