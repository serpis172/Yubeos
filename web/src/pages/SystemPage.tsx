import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { cancelJob, getAlertRules, getNotificationSettings, getSMTPSettings, getSystemInfo, listJobs, setAlertRule, setNotificationSettings, setSMTPSettings, uploadRestore, type AlertRule } from "../lib/client";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useMe } from "../auth/useMe";
import { getLang, hasKey, useT, type Key } from "../i18n";
import { formatUptime } from "../dashboard/format";
import { Skeleton } from "../components/Skeleton";
import { LoadError } from "../components/LoadError";
import { Badge, Field, type BadgeTone } from "../components";
import { ALL_TOPICS, useEvents, useEventsConnected } from "../lib/events";
import styles from "./Page.module.css";

/** Settings → System: what this build and this host are (`GET /system/info`), read-only, plus the admin cards. */
export function SystemPage() {
  return (
    <StepUpProvider>
      <SystemBody />
    </StepUpProvider>
  );
}

function SystemBody() {
  const t = useT();
  useEffect(() => { document.title = `${t("system.title")} · Yubeos`; }, [t]);
  const me = useMe();
  const qc = useQueryClient();
  const connected = useEventsConnected(ALL_TOPICS);
  const q = useQuery({
    queryKey: ["system-info"],
    queryFn: ({ signal }) => getSystemInfo(signal),
    refetchInterval: connected ? false : 30_000,
    retry: false,
  });
  useEvents(ALL_TOPICS, () => { void qc.invalidateQueries({ queryKey: ["system-info"] }); });

  return (
    <div className={styles.page}>
      <h1>{t("system.title")}</h1>
      <section className={styles.card} aria-label={t("system.title")}>
        <p className={styles.hint}>{t("system.hint")}</p>
        {q.isPending && <Skeleton lines={4} label={t("system.loading")} />}
        {q.isError && <LoadError message={t("system.failed")} onRetry={() => void q.refetch()} />}
        {q.data && (
          <dl className={styles.infoList}>
            <dt>{t("system.host")}</dt><dd>{q.data.hostname}</dd>
            <dt>{t("system.version")}</dt><dd>{q.data.version}</dd>
            <dt>{t("system.uptime")}</dt><dd>{formatUptime(q.data.uptimeSeconds ?? 0, getLang())}</dd>
            <dt>{t("system.os")}</dt><dd>{q.data.os?.name} {q.data.os?.version}</dd>
            <dt>{t("system.kernel")}</dt><dd>{q.data.os?.kernel || "—"}</dd>
            <dt>{t("system.demo")}</dt><dd>{q.data.demoMode ? t("system.demoOn") : t("system.demoOff")}</dd>
          </dl>
        )}
      </section>

      {me.data?.role === "admin" && (
        <>
          <section className={styles.card} aria-label={t("system.backup")}>
            <h2>{t("system.backup")}</h2>
            <p className={styles.hint}>{t("system.backupHint")}</p>
            <div className={styles.row}>
              <a className={styles.button} href="/api/v1/system/export" download>{t("system.backupDownload")}</a>
            </div>
          </section>
          <RestoreCard />
          <JobsCard />
          <NotificationsCard />
          <SmtpCard />
          <AlertRulesCard />
        </>
      )}

      {q.data && (
        <section className={styles.card} aria-label={t("system.capabilities")}>
          <h2>{t("system.capabilities")}</h2>
          <p className={styles.hint}>{t("system.capabilitiesHint")}</p>
          <ul className={styles.list}>
            {Object.entries(q.data.capabilities).sort(([a], [b]) => a.localeCompare(b)).map(([name, ok]) => (
              <li key={name} className={styles.item}>
                <div className={styles.grow}><b>{name}</b></div>
                <Badge tone={ok ? "ok" : "danger"}>{ok ? t("system.available") : t("system.missing")}</Badge>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

const isCancelled = (e: unknown) => e instanceof Error && e.message === "cancelled";

/**
 * Restore from an uploaded archive (docs/ROADMAP.md Item 8). The archive is verified and queued; yubeosd applies it
 * before opening the database on its next start, so the page asks for the restart instead of pretending it is live.
 */
function RestoreCard() {
  const t = useT();
  const stepUp = useStepUp();
  const [file, setFile] = useState<File | null>(null);
  const [typed, setTyped] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const send = useMutation({
    mutationFn: (f: File) => stepUp(() => uploadRestore(f, typed)),
    onSuccess: (res) => {
      setFile(null);
      setTyped("");
      setError("");
      setNotice(t("system.restoreQueued", { version: res.appVersion || String(res.schemaVersion) }));
    },
    onError: (e) => { if (!isCancelled(e)) { setNotice(""); setError(String((e as Error).message)); } },
  });

  return (
    <section className={styles.card} aria-label={t("system.restore")}>
      <h2>{t("system.restore")}</h2>
      <p className={styles.hint}>{t("system.restoreHint")}</p>
      <Field label={t("system.restoreFile")} htmlFor="restore-file">
        <input id="restore-file" type="file" accept=".tar.gz,.tgz,application/gzip"
          onChange={(e) => { setNotice(""); setError(""); setFile(e.target.files?.[0] ?? null); }} />
      </Field>
      <Field label={t("system.restoreTyped")} htmlFor="restore-typed">
        <input id="restore-typed" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" />
      </Field>
      <div className={styles.row}>
        <button type="button" className={styles.danger} disabled={!file || typed !== "restore" || send.isPending}
          onClick={() => { if (file) send.mutate(file); }}>
          {send.isPending ? t("system.restoreSending") : t("system.restoreButton")}
        </button>
      </div>
      {notice && <p className={styles.muted} role="status">{notice}</p>}
      {error && <p className={styles.error} role="alert">{error}</p>}
    </section>
  );
}

/**
 * The alert webhook (docs/ROADMAP.md Item 5). The URL is a secret — ntfy, Gotify and Slack-compatible endpoints carry
 * a token in it — so the page shows only the host it is configured for and asks for the full URL again to change it.
 */
const JOB_TONE: Record<string, BadgeTone> = {
  succeeded: "ok", running: "ok", queued: "warn", failed: "danger", cancelled: "warn",
};

/** The job registry (docs/API.md §2): state, progress and a cancel button for work that outlives one request. */
function JobsCard() {
  const t = useT();
  const qc = useQueryClient();
  const connected = useEventsConnected(["job"]);
  const jobs = useQuery({
    queryKey: ["jobs"], queryFn: ({ signal }) => listJobs("", 10, signal), refetchInterval: connected ? false : 4000,
  });
  useEvents(["job"], () => { void qc.invalidateQueries({ queryKey: ["jobs"] }); });
  const cancel = useMutation({ mutationFn: (id: string) => cancelJob(id), onSuccess: () => void qc.invalidateQueries({ queryKey: ["jobs"] }) });

  return (
    <section className={styles.card} aria-label={t("system.jobs")}>
      <h2>{t("system.jobs")}</h2>
      <p className={styles.hint}>{t("system.jobsHint")}</p>
      {jobs.isError && <LoadError message={t("system.jobsFailed")} onRetry={() => void jobs.refetch()} />}
      {jobs.data && jobs.data.items.length === 0 && <p className={styles.muted}>{t("system.jobsEmpty")}</p>}
      <ul className={styles.list}>
        {(jobs.data?.items ?? []).map((j) => (
          <li key={j.id} className={styles.item}>
            <div className={styles.grow}>
              <b>{j.kind}</b>
              <span className={styles.muted}>
                {new Date(j.createdAt).toLocaleString(undefined, { dateStyle: "short", timeStyle: "short" })} · {j.actor}
                {j.message ? ` · ${j.message}` : ""}
              </span>
              {j.state === "running" && (
                <span className={styles.muted}>{t("system.jobsProgress", { pct: Math.round(j.progress * 100) })}</span>
              )}
              {j.error && <span className={styles.muted}>{j.error}</span>}
            </div>
            <Badge tone={JOB_TONE[j.state] ?? "warn"}>{t(`jobs.state.${j.state}` as Key)}</Badge>
            {(j.state === "queued" || j.state === "running") && (
              <button type="button" className={styles.secondary} disabled={cancel.isPending} onClick={() => cancel.mutate(j.id)}>
                {t("system.jobsCancel")}
              </button>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function NotificationsCard() {
  const t = useT();
  const stepUp = useStepUp();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["notification-settings"], queryFn: ({ signal }) => getNotificationSettings(signal), retry: false });
  const [url, setUrl] = useState("");
  const [severityChoice, setSeverity] = useState<"warning" | "critical" | null>(null);
  const [notice, setNotice] = useState("");
  // The stored severity is the default until the administrator picks one.
  const severity = severityChoice ?? (q.data?.minSeverity === "critical" ? "critical" : "warning");

  const save = useMutation({
    // The route is step-up: a stale session answers 403, the dialog asks for the factor and the call is retried once.
    mutationFn: (disable: boolean) =>
      stepUp(() => setNotificationSettings(disable ? { webhookUrl: "", minSeverity: severity } : { webhookUrl: url.trim(), minSeverity: severity })),
    onSuccess: () => {
      setUrl("");
      setNotice(t("system.saved"));
      void qc.invalidateQueries({ queryKey: ["notification-settings"] });
    },
    onError: (e) => { if (!isCancelled(e)) setNotice(String((e as Error).message)); },
  });

  return (
    <section className={styles.card} aria-label={t("system.notifications")}>
      <h2>{t("system.notifications")}</h2>
      <p className={styles.hint}>{t("system.notificationsHint")}</p>
      {q.isError && <LoadError message={t("system.failed")} onRetry={() => void q.refetch()} />}
      {q.data && (
        <p className={styles.muted}>
          {q.data.configured ? t("system.webhookConfigured", { host: q.data.host ?? "—" }) : t("system.webhookNone")}
        </p>
      )}
      <Field label={t("system.webhook")} htmlFor="webhook-url">
        <input id="webhook-url" type="url" inputMode="url" autoComplete="off" placeholder={t("system.webhookPlaceholder")}
          value={url} onChange={(e) => setUrl(e.target.value)} maxLength={2048} />
      </Field>
      <Field label={t("system.minSeverity")} htmlFor="webhook-severity">
        <select id="webhook-severity" value={severity} onChange={(e) => setSeverity(e.target.value === "critical" ? "critical" : "warning")}>
          <option value="warning">{t("system.severityWarning")}</option>
          <option value="critical">{t("system.severityCritical")}</option>
        </select>
      </Field>
      <div className={styles.row}>
        <button type="button" className={styles.button} disabled={save.isPending || url.trim() === ""} onClick={() => save.mutate(false)}>
          {save.isPending ? t("system.saving") : t("system.save")}
        </button>
        {q.data?.configured && (
          <button type="button" className={styles.danger} disabled={save.isPending} onClick={() => save.mutate(true)}>
            {t("system.webhookRemove")}
          </button>
        )}
      </div>
      {notice && <p className={styles.muted} role="status">{notice}</p>}
    </section>
  );
}

/** A-09: per-rule enable flag, thresholds and rule-level silence (the alert rules card). */
function AlertRulesCard() {
  const t = useT();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["alert-rules"], queryFn: ({ signal }) => getAlertRules(signal), retry: false });

  return (
    <section className={styles.card} aria-label={t("system.alertRules")}>
      <h2>{t("system.alertRules")}</h2>
      <p className={styles.hint}>{t("system.alertRulesHint")}</p>
      {q.isError && <LoadError message={t("system.failed")} onRetry={() => void q.refetch()} />}
      {q.data && (
        <ul className={styles.list}>
          {q.data.items.map((rule) => (
            <AlertRuleRow key={rule.rule} rule={rule} onSaved={() => void qc.invalidateQueries({ queryKey: ["alert-rules"] })} />
          ))}
        </ul>
      )}
    </section>
  );
}

function AlertRuleRow({ rule, onSaved }: { rule: AlertRule; onSaved: () => void }) {
  const t = useT();
  const stepUp = useStepUp();
  const key = `alerts.rule.${rule.rule}` as Key;
  const label = hasKey(key) ? t(key) : rule.rule;
  const hasThresholds = (rule.defaultWarn ?? 0) > 0;
  const [enabled, setEnabled] = useState(rule.enabled);
  const [warn, setWarn] = useState(rule.warnThreshold > 0 ? String(rule.warnThreshold) : "");
  const [crit, setCrit] = useState(rule.critThreshold > 0 ? String(rule.critThreshold) : "");
  const [notice, setNotice] = useState("");
  const save = useMutation({
    mutationFn: (opts: { silencedUntil?: number } = {}) =>
      stepUp(() => setAlertRule(rule.rule, {
        enabled,
        warnThreshold: hasThresholds ? Number(warn) || 0 : 0,
        critThreshold: hasThresholds ? Number(crit) || 0 : 0,
        silencedUntil: opts.silencedUntil ?? rule.silencedUntil ?? 0,
      })),
    onSuccess: () => { setNotice(t("system.ruleSaved")); onSaved(); },
    onError: (e) => { if (!isCancelled(e)) { setNotice(""); setNotice(t("system.ruleFailed")); } },
  });
  const until = rule.silencedUntil ?? 0;

  return (
    <li className={styles.item} aria-label={label}>
      <div className={styles.grow}>
        <b>{label}</b>
        <div className={styles.row}>
          <label className={styles.muted}>
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />{" "}
            {t("system.ruleEnabled")}
          </label>
          {hasThresholds && (
            <>
              <input type="number" min={0} step="any" style={{ width: 90 }} value={warn}
                aria-label={`${t("system.ruleWarn")} — ${label}`} placeholder={String(rule.defaultWarn ?? "")}
                onChange={(e) => setWarn(e.target.value)} />
              <input type="number" min={0} step="any" style={{ width: 90 }} value={crit}
                aria-label={`${t("system.ruleCrit")} — ${label}`} placeholder={String(rule.defaultCrit ?? "")}
                onChange={(e) => setCrit(e.target.value)} />
            </>
          )}
          <button type="button" className={styles.secondary} disabled={save.isPending} onClick={() => save.mutate({})}>
            {save.isPending ? t("system.saving") : t("system.ruleSave")}
          </button>
          <button type="button" className={styles.secondary} disabled={save.isPending}
            onClick={() => save.mutate({ silencedUntil: Date.now() + 24 * 3600 * 1000 })}>
            {t("system.ruleSilence24")}
          </button>
          {until > 0 && (
            <button type="button" className={styles.link} disabled={save.isPending} onClick={() => save.mutate({ silencedUntil: 0 })}>
              {t("system.ruleClearSilence")}
            </button>
          )}
        </div>
        {until > 0 && (
          <span className={styles.muted}>
            {t("system.ruleSilencedUntil", { when: new Date(until).toLocaleString(getLang(), { dateStyle: "short", timeStyle: "short" }) })}
          </span>
        )}
        {notice && <p className={styles.muted} role="status">{notice}</p>}
      </div>
    </li>
  );
}

type SmtpDraft = {
  host?: string; port?: string; from?: string; to?: string;
  username?: string; password?: string; security?: "starttls" | "tls" | "none"; severity?: "warning" | "critical";
};

/**
 * The alert mail channel (docs/modules/health.md §4). The password is a secret: the page never receives it, an empty
 * field keeps the stored one, and the stored password is never sent back to the browser.
 */
function SmtpCard() {
  const t = useT();
  const stepUp = useStepUp();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["smtp-settings"], queryFn: ({ signal }) => getSMTPSettings(signal), retry: false });
  // One draft of the edited fields: anything untouched falls back to what the server stores.
  const [draft, setDraft] = useState<SmtpDraft>({});
  const [notice, setNotice] = useState("");
  const host = draft.host ?? q.data?.host ?? "";
  const port = draft.port ?? String(q.data?.port ?? 587);
  const from = draft.from ?? q.data?.from ?? "";
  const to = draft.to ?? (q.data?.to ?? []).join(", ");
  const username = draft.username ?? "";
  const password = draft.password ?? "";
  const security = draft.security ?? (q.data?.security === "tls" || q.data?.security === "none" ? q.data.security : "starttls");
  const severity = draft.severity ?? (q.data?.minSeverity === "critical" ? "critical" : "warning");
  const set = (patch: SmtpDraft) => setDraft((cur) => ({ ...cur, ...patch }));

  const save = useMutation({
    mutationFn: (disable: boolean) =>
      stepUp(() => setSMTPSettings({
        host: disable ? "" : host.trim(),
        port: Number(port) || 0,
        from: from.trim(),
        to: to.split(",").map((v) => v.trim()).filter(Boolean),
        username: username.trim(),
        password,
        security,
        minSeverity: severity,
      })),
    onSuccess: () => {
      set({ password: "" });
      setNotice(t("system.saved"));
      void qc.invalidateQueries({ queryKey: ["smtp-settings"] });
    },
    onError: (e) => { if (!isCancelled(e)) setNotice(String((e as Error).message)); },
  });

  return (
    <section className={styles.card} aria-label={t("system.smtp")}>
      <h2>{t("system.smtp")}</h2>
      <p className={styles.hint}>{t("system.smtpHint")}</p>
      {q.isError && <LoadError message={t("system.failed")} onRetry={() => void q.refetch()} />}
      {q.data && (
        <p className={styles.muted}>
          {q.data.configured
            ? t("system.smtpConfigured", { host: q.data.host ?? "—", to: (q.data.to ?? []).join(", ") || "—" })
            : t("system.smtpNone")}
        </p>
      )}
      <Field label={t("system.smtpHost")} htmlFor="smtp-host">
        <input id="smtp-host" autoComplete="off" value={host} onChange={(e) => set({ host: e.target.value })} maxLength={255} />
      </Field>
      <Field label={t("system.smtpPort")} htmlFor="smtp-port">
        <input id="smtp-port" type="number" min={1} max={65535} value={port} onChange={(e) => set({ port: e.target.value })} />
      </Field>
      <Field label={t("system.smtpSecurity")} htmlFor="smtp-security">
        <select id="smtp-security" value={security} onChange={(e) => set({ security: e.target.value as "starttls" | "tls" | "none" })}>
          <option value="starttls">{t("system.smtpStarttls")}</option>
          <option value="tls">{t("system.smtpTls")}</option>
          <option value="none">{t("system.smtpNoneSecurity")}</option>
        </select>
      </Field>
      <Field label={t("system.smtpFrom")} htmlFor="smtp-from">
        <input id="smtp-from" type="email" autoComplete="off" value={from} onChange={(e) => set({ from: e.target.value })} maxLength={320} />
      </Field>
      <Field label={t("system.smtpTo")} htmlFor="smtp-to">
        <input id="smtp-to" autoComplete="off" value={to} onChange={(e) => set({ to: e.target.value })} />
      </Field>
      <Field label={t("system.smtpUsername")} htmlFor="smtp-username">
        <input id="smtp-username" autoComplete="username" value={username} onChange={(e) => set({ username: e.target.value })} maxLength={255} />
      </Field>
      <Field label={t("system.smtpPassword")} htmlFor="smtp-password">
        <input id="smtp-password" type="password" autoComplete="new-password" value={password}
          onChange={(e) => set({ password: e.target.value })} placeholder={t("system.smtpPasswordKeep")} />
      </Field>
      <Field label={t("system.minSeverity")} htmlFor="smtp-severity">
        <select id="smtp-severity" value={severity} onChange={(e) => set({ severity: e.target.value === "critical" ? "critical" : "warning" })}>
          <option value="warning">{t("system.severityWarning")}</option>
          <option value="critical">{t("system.severityCritical")}</option>
        </select>
      </Field>
      <div className={styles.row}>
        <button type="button" className={styles.button} disabled={save.isPending || host.trim() === ""} onClick={() => save.mutate(false)}>
          {save.isPending ? t("system.saving") : t("system.save")}
        </button>
        {q.data?.configured && (
          <button type="button" className={styles.danger} disabled={save.isPending} onClick={() => save.mutate(true)}>
            {t("system.webhookRemove")}
          </button>
        )}
      </div>
      {notice && <p className={styles.muted} role="status">{notice}</p>}
    </section>
  );
}
