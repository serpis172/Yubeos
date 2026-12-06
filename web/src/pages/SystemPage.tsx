import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getNotificationSettings, getSystemInfo, setNotificationSettings } from "../lib/api";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useMe } from "../auth/useMe";
import { useT } from "../i18n";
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
  const q = useQuery({
    queryKey: ["system-info"],
    queryFn: ({ signal }) => getSystemInfo(signal),
    refetchInterval: 30_000,
    retry: false,
  });

  const uptime = (seconds: number) => {
    const d = Math.floor(seconds / 86400);
    const h = Math.floor((seconds % 86400) / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    return d > 0 ? `${d}d ${h}h` : `${h}h ${m}m`;
  };

  return (
    <div className={styles.page}>
      <h1>{t("system.title")}</h1>
      <section className={styles.card} aria-label={t("system.title")}>
        <p className={styles.hint}>{t("system.hint")}</p>
        {q.isPending && <p className={styles.hint}>{t("system.loading")}</p>}
        {q.isError && <p className={styles.error} role="alert">{t("system.failed")}</p>}
        {q.data && (
          <table className={styles.table}>
            <tbody>
              <tr><th scope="row">{t("system.host")}</th><td>{q.data.hostname}</td></tr>
              <tr><th scope="row">{t("system.version")}</th><td>{q.data.version}</td></tr>
              <tr><th scope="row">{t("system.uptime")}</th><td>{uptime(q.data.uptimeSeconds ?? 0)}</td></tr>
              <tr><th scope="row">{t("system.os")}</th><td>{q.data.os?.name} {q.data.os?.version}</td></tr>
              <tr><th scope="row">{t("system.kernel")}</th><td>{q.data.os?.kernel || "—"}</td></tr>
              <tr><th scope="row">{t("system.demo")}</th><td>{q.data.demoMode ? t("system.demoOn") : t("system.demoOff")}</td></tr>
            </tbody>
          </table>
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
          <NotificationsCard />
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
                <span className={`${styles.pill} ${ok ? styles.ok : styles.fail}`}>
                  {ok ? t("system.available") : t("system.missing")}
                </span>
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
 * The alert webhook (docs/ROADMAP.md Item 5). The URL is a secret — ntfy, Gotify and Slack-compatible endpoints carry
 * a token in it — so the page shows only the host it is configured for and asks for the full URL again to change it.
 */
function NotificationsCard() {
  const t = useT();
  const stepUp = useStepUp();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["notification-settings"], queryFn: ({ signal }) => getNotificationSettings(signal), retry: false });
  const [url, setUrl] = useState("");
  const [severity, setSeverity] = useState<"warning" | "critical">("warning");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    if (q.data) setSeverity(q.data.minSeverity === "critical" ? "critical" : "warning");
  }, [q.data]);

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
      {q.isError && <p className={styles.error} role="alert">{t("system.failed")}</p>}
      {q.data && (
        <p className={styles.muted}>
          {q.data.configured ? t("system.webhookConfigured", { host: q.data.host ?? "—" }) : t("system.webhookNone")}
        </p>
      )}
      <div className={styles.field}>
        <label htmlFor="webhook-url">{t("system.webhook")}</label>
        <input id="webhook-url" type="url" inputMode="url" autoComplete="off" placeholder={t("system.webhookPlaceholder")}
          value={url} onChange={(e) => setUrl(e.target.value)} maxLength={2048} />
      </div>
      <div className={styles.field}>
        <label htmlFor="webhook-severity">{t("system.minSeverity")}</label>
        <select id="webhook-severity" value={severity} onChange={(e) => setSeverity(e.target.value === "critical" ? "critical" : "warning")}>
          <option value="warning">{t("system.severityWarning")}</option>
          <option value="critical">{t("system.severityCritical")}</option>
        </select>
      </div>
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
