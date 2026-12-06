import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { getSystemInfo } from "../lib/api";
import { useMe } from "../auth/useMe";
import { useT } from "../i18n";
import styles from "./Page.module.css";

/** Settings → System: what this build and this host are (`GET /system/info`), read-only. */
export function SystemPage() {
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
        <section className={styles.card} aria-label={t("system.backup")}>
          <h2>{t("system.backup")}</h2>
          <p className={styles.hint}>{t("system.backupHint")}</p>
          <div className={styles.row}>
            <a className={styles.button} href="/api/v1/system/export" download>{t("system.backupDownload")}</a>
          </div>
        </section>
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
