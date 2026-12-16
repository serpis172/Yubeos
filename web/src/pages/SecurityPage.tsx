import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { PasskeyAdd } from "../auth/factors/PasskeyAdd";
import { RecoveryCodes } from "../auth/factors/RecoveryCodes";
import { TotpEnroll } from "../auth/factors/TotpEnroll";
import { authErrorMessage } from "../auth/messages";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useMe } from "../auth/useMe";
import {
  changePassword, createApiToken, getFactors, getRemoteStatus, listApiTokens, listDevices, passkeyRemove, regenerateRecoveryCodes,
  revokeAllDevices, revokeApiToken, revokeDevice, setLockdown, totpRemove, type ApiTokenCreated,
} from "../lib/client";
import { getLang, useT } from "../i18n";
import { Skeleton } from "../components/Skeleton";
import { LoadError } from "../components/LoadError";
import { Badge, Field, type BadgeTone } from "../components";
import styles from "./Page.module.css";

const toneFor = (s: string): BadgeTone => (s === "ok" ? "ok" : s === "warn" ? "warn" : s === "fail" ? "danger" : "neutral");

const fmt = (iso: string | undefined) => (iso ? new Date(iso).toLocaleDateString(getLang(), { year: "numeric", month: "short", day: "numeric" }) : "");

function Card({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section className={styles.card} aria-label={title}>
      <h2>{title}</h2>
      {hint && <p className={styles.hint}>{hint}</p>}
      {children}
    </section>
  );
}

export function SecurityPage() {
  const t = useT();
  useEffect(() => { document.title = `${t("sec.title")} · Yubeos`; }, [t]);
  const me = useMe();
  return (
    <StepUpProvider>
      <div className={styles.page}>
        <h1>{t("sec.title")}</h1>
        <FactorsCard />
        <DevicesCard />
        <PasswordCard />
        <TokensCard />
        {me.data?.role === "admin" && <RemoteCard />}
      </div>
    </StepUpProvider>
  );
}

type Adding = null | "totp" | "passkey" | { codes: string[] };

function FactorsCard() {
  const t = useT();
  const qc = useQueryClient();
  const stepUp = useStepUp();
  const q = useQuery({ queryKey: ["factors"], queryFn: ({ signal }) => getFactors(signal) });
  const [adding, setAdding] = useState<Adding>(null);
  const [error, setError] = useState("");
  const refresh = () => void qc.invalidateQueries({ queryKey: ["factors"] });
  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await stepUp(fn); refresh(); } catch (e) { if (!(e instanceof Error && e.message === "cancelled")) setError(authErrorMessage(e)); }
  };

  if (q.isPending) return <Card title={t("sec.factors")}><Skeleton lines={3} label={t("sec.loading")} /></Card>;
  if (q.isError) return <Card title={t("sec.factors")}><LoadError message={t("sec.loadFailed")} onRetry={() => void q.refetch()} /></Card>;
  const f = q.data;

  if (adding === "totp") return <Card title={t("sec.factors")}><TotpEnroll onEnrolled={(codes) => { refresh(); setAdding({ codes }); }} onCancel={() => setAdding(null)} /></Card>;
  if (adding === "passkey") return <Card title={t("sec.factors")}><PasskeyAdd onAdded={() => { refresh(); setAdding(null); }} onCancel={() => setAdding(null)} /></Card>;
  if (adding && typeof adding === "object") return <Card title={t("sec.factors")}><RecoveryCodes codes={adding.codes} onDone={() => setAdding(null)} /></Card>;

  return (
    <Card title={t("sec.factors")} hint={t("sec.factorsHint") + (f.required ? " " + t("sec.required") : "")}>
      {error && <p className={styles.error} role="alert">{error}</p>}
      <ul className={styles.list}>
        <li className={styles.item}>
          <div className={styles.grow}><b>{t("sec.totp")}</b></div>
          <Badge tone={f.totp ? "ok" : "neutral"}>{f.totp ? t("sec.totpOn") : t("sec.totpOff")}</Badge>
          {f.totp
            ? <button type="button" className={styles.danger} onClick={() => void act(totpRemove)}>{t("sec.remove")}</button>
            : <button type="button" className={styles.button} onClick={() => setAdding("totp")}>{t("sec.enable")}</button>}
        </li>
      </ul>
      <h3>{t("sec.passkeys")}</h3>
      {f.passkeys.length === 0 ? <p className={styles.muted}>{t("sec.passkeysNone")}</p> : (
        <ul className={styles.list}>
          {f.passkeys.map((p) => (
            <li key={p.id} className={styles.item}>
              <div className={styles.grow}>
                <b>{p.label}</b>
                <span className={styles.muted}>{t("sec.created", { date: fmt(p.createdAt) })} · {p.lastUsedAt ? t("sec.lastUsed", { date: fmt(p.lastUsedAt) }) : t("sec.never")}</span>
              </div>
              {p.flagged && <Badge tone="danger">{t("sec.passkeyFlagged")}</Badge>}
              <button type="button" className={styles.danger} onClick={() => void act(() => passkeyRemove(p.id))}>{t("sec.remove")}</button>
            </li>
          ))}
        </ul>
      )}
      <div className={styles.row}>
        <button type="button" className={styles.secondary} onClick={() => setAdding("passkey")}>{t("sec.passkeyAdd")}</button>
      </div>
      <h3>{t("sec.recovery")}</h3>
      <div className={styles.row}>
        <span className={styles.muted}>{t("sec.recoveryLeft", { n: f.recoveryCodesLeft })} · {t("sec.recoveryRegenHint")}</span>
        <button type="button" className={styles.secondary} disabled={!f.totp}
                onClick={() => void act(async () => { const r = await regenerateRecoveryCodes(); setAdding({ codes: r.codes }); })}>
          {t("sec.recoveryRegen")}
        </button>
      </div>
    </Card>
  );
}

function DevicesCard() {
  const t = useT();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["devices"], queryFn: ({ signal }) => listDevices(signal) });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["devices"] });
  const [error, setError] = useState("");
  const revoke = async (id: string) => {
    setError("");
    try { await revokeDevice(id); refresh(); } catch (e) { setError(authErrorMessage(e)); }
  };
  const revokeAll = async () => {
    if (!window.confirm(t("sec.revokeAllConfirm"))) return;
    setError("");
    try { await revokeAllDevices(); window.location.assign("/"); } catch (e) { setError(authErrorMessage(e)); }
  };
  return (
    <Card title={t("sec.devices")} hint={t("sec.devicesHint")}>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {q.isPending && <Skeleton lines={3} label={t("sec.loading")} />}
      {q.isError && <LoadError message={t("sec.loadFailed")} onRetry={() => void q.refetch()} />}
      {q.data && (
        <ul className={styles.list}>
          {q.data.items.map((d) => (
            <li key={d.id} className={styles.item}>
              <div className={styles.grow}>
                <b>{d.label}{d.current && <> · <span className={styles.muted}>{t("sec.thisDevice")}</span></>}</b>
                <span className={styles.muted}>
                  {d.kind === "session" ? t("sec.kindSession") : t("sec.kindTrusted")}{d.lastIp ? ` · ${d.lastIp}` : ""} · {fmt(d.lastUsedAt)}{d.expiresAt ? ` · ${t("sec.expires", { date: fmt(d.expiresAt) })}` : ""}
                </span>
              </div>
              {!d.current && <button type="button" className={styles.danger} onClick={() => void revoke(d.id)}>{t("sec.revoke")}</button>}
            </li>
          ))}
        </ul>
      )}
      <div className={styles.row}>
        <button type="button" className={styles.danger} onClick={() => void revokeAll()}>{t("sec.revokeAll")}</button>
      </div>
    </Card>
  );
}

function PasswordCard() {
  const t = useT();
  const uid = useId();
  const stepUp = useStepUp();
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (next.length < 12) return setMsg({ ok: false, text: t("sec.passwordShort") });
    if (next !== again) return setMsg({ ok: false, text: t("sec.passwordMismatch") });
    setBusy(true);
    setMsg(null);
    try {
      // TD-019: a second factor, when enrolled, must confirm the change (the server asks for step-up).
      await stepUp(() => changePassword(cur, next));
      setMsg({ ok: true, text: t("sec.passwordChanged") });
      setCur(""); setNext(""); setAgain("");
    } catch (err) {
      setMsg({ ok: false, text: authErrorMessage(err) });
    } finally { setBusy(false); }
  }

  return (
    <Card title={t("sec.password")}>
      <form onSubmit={(e) => void submit(e)} className={styles.panel} noValidate>
        {msg && <p className={msg.ok ? styles.success : styles.error} role="alert">{msg.text}</p>}
        <Field label={t("sec.currentPassword")} htmlFor={`${uid}-c`}>
          <input id={`${uid}-c`} type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} />
        </Field>
        <Field label={t("sec.newPassword")} htmlFor={`${uid}-n`}>
          <input id={`${uid}-n`} type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
        </Field>
        <Field label={t("sec.confirmPassword")} htmlFor={`${uid}-a`}>
          <input id={`${uid}-a`} type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
        </Field>
        <div className={styles.row}><button type="submit" className={styles.button} disabled={busy || !cur || !next}>{t("sec.changePassword")}</button></div>
      </form>
    </Card>
  );
}

/** API tokens (TD-021): bearer credentials for scripts, created behind step-up and shown exactly once. */
function TokensCard() {
  const t = useT();
  const qc = useQueryClient();
  const stepUp = useStepUp();
  const q = useQuery({ queryKey: ["api-tokens"], queryFn: ({ signal }) => listApiTokens(signal) });
  const [name, setName] = useState("");
  const [days, setDays] = useState(30);
  const [created, setCreated] = useState<ApiTokenCreated | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["api-tokens"] });

  const create = async () => {
    setBusy(true); setError("");
    try {
      const tok = await stepUp(() => createApiToken(name.trim(), ["read"], days));
      setCreated(tok); setName(""); refresh();
    } catch (e) {
      if (!(e instanceof Error && e.message === "cancelled")) setError(authErrorMessage(e));
    } finally { setBusy(false); }
  };
  const revoke = async (id: string) => {
    setError("");
    try { await stepUp(() => revokeApiToken(id)); refresh(); }
    catch (e) { if (!(e instanceof Error && e.message === "cancelled")) setError(authErrorMessage(e)); }
  };

  return (
    <Card title={t("tokens.title")} hint={t("tokens.intro")}>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {created && (
        <div className={styles.panel}>
          <b>{t("tokens.created")}</b>
          <code>{created.token}</code>
          <span className={styles.muted}>{t("tokens.copyHint")}</span>
        </div>
      )}
      {q.isPending && <Skeleton lines={3} label={t("sec.loading")} />}
      {q.isError && <LoadError message={t("tokens.loadFailed")} onRetry={() => void q.refetch()} />}
      {q.data && q.data.length === 0 && <p className={styles.muted}>{t("tokens.empty")}</p>}
      <ul className={styles.list}>
        {(q.data ?? []).map((tok) => (
          <li key={tok.id} className={styles.item}>
            <div className={styles.grow}>
              <b>{tok.name}</b>
              <span className={styles.muted}>
                {tok.scopes.join(", ")} · {t("tokens.expires", { when: fmt(tok.expiresAt) })}
                {tok.lastUsedAt ? ` · ${t("tokens.lastUsed", { when: fmt(tok.lastUsedAt) })}` : ""}
              </span>
            </div>
            <button type="button" className={styles.danger} onClick={() => void revoke(tok.id)}>{t("tokens.revoke")}</button>
          </li>
        ))}
      </ul>
      <div className={styles.row}>
        <input aria-label={t("tokens.name")} placeholder={t("tokens.name")} value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
        <select aria-label={t("tokens.expires", { when: "" })} value={days} onChange={(e) => setDays(Number(e.target.value))}>
          {[7, 30, 90, 365].map((d) => <option key={d} value={d}>{d} d</option>)}
        </select>
        <button type="button" className={styles.button} disabled={busy || name.trim().length < 2} onClick={() => void create()}>
          {t("tokens.create")}
        </button>
      </div>
    </Card>
  );
}

function RemoteCard() {
  const t = useT();
  const qc = useQueryClient();
  const stepUp = useStepUp();
  const q = useQuery({ queryKey: ["remote-status"], queryFn: ({ signal }) => getRemoteStatus(signal) });
  const [error, setError] = useState("");
  if (q.isPending) return <Card title={t("sec.remote")}><Skeleton lines={3} label={t("sec.loading")} /></Card>;
  if (q.isError) return <Card title={t("sec.remote")}><LoadError message={t("sec.loadFailed")} onRetry={() => void q.refetch()} /></Card>;
  const s = q.data;
  const toggle = async () => {
    setError("");
    try {
      await stepUp(() => setLockdown(!s.lockdown));
      void qc.invalidateQueries({ queryKey: ["remote-status"] });
    } catch (e) { if (!(e instanceof Error && e.message === "cancelled")) setError(authErrorMessage(e)); }
  };
  return (
    <Card title={t("sec.remote")} hint={t("sec.remoteHint")}>
      {error && <p className={styles.error} role="alert">{error}</p>}
      <p><b>{t("sec.exposure")}:</b> {s.exposure === "remote" ? t("sec.exposureRemote") : t("sec.exposureLan")}</p>
      <ul className={styles.list}>
        {s.checks.map((c) => (
          <li key={c.id} className={styles.item}>
            <Badge tone={toneFor(c.status)}>{c.status.toUpperCase()}</Badge>
            <div className={styles.grow}><b>{c.title}</b>{c.detail && <span className={styles.muted}>{c.detail}</span>}</div>
          </li>
        ))}
      </ul>
      <div className={styles.row}>
        <span><b>{t("sec.lockdown")}:</b> {s.lockdown ? t("sec.lockdownOn") : t("sec.lockdownOff")}</span>
        <button type="button" className={s.lockdown ? styles.secondary : styles.danger} onClick={() => void toggle()}>
          {s.lockdown ? t("sec.lockdownDisable") : t("sec.lockdownEnable")}
        </button>
      </div>
      <p className={styles.muted}>{t("sec.lockdownHint")}</p>
    </Card>
  );
}
