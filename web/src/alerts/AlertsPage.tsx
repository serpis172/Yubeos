import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { acknowledgeAlert, checkAlerts, getAlerts, silenceAlert, type Alert } from "../lib/api";
import { useMe } from "../auth/useMe";
import { getLang, useT } from "../i18n";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

/**
 * The health alerts page (docs/ROADMAP.md A-M13, [health](../../../docs/modules/health.md)). The dashboard card shows
 * what is open now; this page adds the history, filters by rule/severity/state and the resolution time, so "the disk
 * was degraded yesterday, how long did it last" has an answer without the API or a shell.
 */
export function AlertsPage() {
  const t = useT();
  useEffect(() => { document.title = `${t("alerts.title")} · Yubeos`; }, [t]);
  const admin = useMe().data?.role === "admin";
  const qc = useQueryClient();

  const [scope, setScope] = useState<"open" | "all">("open");
  const [severity, setSeverity] = useState("all");
  const [rule, setRule] = useState("all");

  const q = useQuery({
    queryKey: ["alerts", scope],
    queryFn: ({ signal }) => getAlerts(scope, signal),
    refetchInterval: 30_000,
    retry: false,
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ["alerts"] });
  const check = useMutation({ mutationFn: checkAlerts, onSuccess: refresh });
  const ack = useMutation({ mutationFn: (id: number) => acknowledgeAlert(id), onSuccess: refresh });
  const silence = useMutation({ mutationFn: (id: number) => silenceAlert(id, 24), onSuccess: refresh });
  const busy = check.isPending || ack.isPending || silence.isPending;

  const items = useMemo(() => q.data?.items ?? [], [q.data]);
  // The rule list comes from the rows on screen: it needs no extra endpoint and never offers a rule that has no rows.
  const rules = useMemo(() => [...new Set(items.map((a) => a.rule))].sort(), [items]);
  const shown = items.filter((a) => (severity === "all" || a.severity === severity) && (rule === "all" || a.rule === rule));

  const when = (ms?: number) =>
    ms ? new Date(ms).toLocaleString(getLang(), { year: "numeric", month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit" }) : "—";
  // No year: the column must fit on one line next to the actions, and the full stamp is in the tooltip.
  const whenShort = (ms: number) =>
    new Date(ms).toLocaleString(getLang(), { month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit" });
  const duration = (a: Alert) => {
    if (a.state !== "resolved") return t("alerts.stillOpen");
    const ms = Math.max(0, a.updatedAt - a.openedAt);
    const minutes = Math.round(ms / 60_000);
    if (minutes < 90) return t("alerts.durationMinutes", { n: String(minutes) });
    const hours = Math.round(minutes / 60);
    return hours < 48 ? t("alerts.durationHours", { n: String(hours) }) : t("alerts.durationDays", { n: String(Math.round(hours / 24)) });
  };
  const tone = (a: Alert) => (a.severity === "critical" ? styles.fail : styles.warn);
  const stateTone = (a: Alert) => (a.state === "resolved" ? styles.ok : a.state === "acknowledged" ? styles.warn : styles.fail);

  return (
    <div className={styles.page}>
      <h1>{t("alerts.title")}</h1>
      <section className={styles.card} aria-label={t("alerts.filters")}>
        <p className={styles.hint}>{t("alerts.pageHint")}</p>
        <div className={styles.row}>
          <div className={styles.field}>
            <label htmlFor="alert-scope">{t("alerts.filterState")}</label>
            <select id="alert-scope" value={scope} onChange={(e) => setScope(e.target.value === "all" ? "all" : "open")}>
              <option value="open">{t("alerts.allStates")}</option>
              <option value="all">{t("alerts.everyState")}</option>
            </select>
          </div>
          <div className={styles.field}>
            <label htmlFor="alert-severity">{t("alerts.filterSeverity")}</label>
            <select id="alert-severity" value={severity} onChange={(e) => setSeverity(e.target.value)}>
              <option value="all">{t("alerts.everySeverity")}</option>
              <option value="warning">warning</option>
              <option value="critical">critical</option>
            </select>
          </div>
          <div className={styles.field}>
            <label htmlFor="alert-rule">{t("alerts.filterRule")}</label>
            <select id="alert-rule" value={rule} onChange={(e) => setRule(e.target.value)}>
              <option value="all">{t("alerts.everyRule")}</option>
              {rules.map((r) => <option key={r} value={r}>{r}</option>)}
            </select>
          </div>
          <div className={styles.row}>
            <button type="button" className={styles.secondary} onClick={() => void q.refetch()} disabled={q.isFetching}>
              {t("alerts.refresh")}
            </button>
            {admin && (
              <button type="button" className={styles.button} onClick={() => check.mutate()} disabled={busy}>
                {check.isPending ? t("alerts.checking") : t("alerts.check")}
              </button>
            )}
          </div>
        </div>
        {q.data && (
          <p className={styles.muted}>
            {t("alerts.summary", { open: String(q.data.summary.open), acknowledged: String(q.data.summary.acknowledged) })}
            {" · "}
            {t("alerts.summarySeverity", { critical: String(q.data.summary.critical), warning: String(q.data.summary.warning) })}
          </p>
        )}
        {q.isError && <LoadError message={t("alerts.failed")} onRetry={() => void q.refetch()} />}
        {check.data && (
          <p className={styles.success} role="status">
            {t("alerts.checked", { opened: String(check.data.opened), resolved: String(check.data.resolved) })}
          </p>
        )}
        {ack.isError && <p className={styles.error} role="alert">{String((ack.error as Error).message)}</p>}
        {silence.isError && <p className={styles.error} role="alert">{String((silence.error as Error).message)}</p>}
      </section>

      <section className={styles.card} aria-label={t("alerts.history")}>
        {q.isPending && <SkeletonTable rows={5} cols={4} label={t("alerts.loading")} />}
        {!q.isPending && shown.length === 0 && <p className={styles.muted}>{t("alerts.none")}</p>}
        {/* minWidth 0 on the wrapper: without it the grid item keeps the table width and the page scrolls sideways. */}
        {shown.length > 0 && (
          <div style={{ overflowX: "auto", minWidth: 0 }}>
            {/* A minimum width keeps the alert text readable instead of wrapping one word per line on a narrow card;
                560 leaves the action column on screen at 1024 px, where the card is about 660 px wide. */}
            <table className={styles.table} style={{ minWidth: 560 }}>
              <thead>
                <tr>
                  <th scope="col">{t("alerts.colAlert")}</th>
                  <th scope="col">{t("alerts.colSeverity")}</th>
                  <th scope="col">{t("alerts.colState")}</th>
                  <th scope="col">{t("alerts.colOpened")}</th>
                  <th scope="col">{t("alerts.colDuration")}</th>
                  <th scope="col" className={styles.stickyEnd}>{t("alerts.colActions")}</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((a) => (
                  <tr key={a.id}>
                    <td style={{ minWidth: 180 }}>
                      <b>{a.title}</b>
                      <div className={styles.muted}>{a.rule} · {a.subject}{a.detail ? ` — ${a.detail}` : ""}</div>
                      {a.acknowledgedBy ? (
                        <div className={styles.muted}>
                          {t("alerts.ackBy", { who: a.acknowledgedBy })}
                          {a.acknowledgedAt ? ` · ${whenShort(a.acknowledgedAt)}` : ""}
                        </div>
                      ) : null}
                    </td>
                    <td><span className={`${styles.pill} ${tone(a)}`}>{a.severity}</span></td>
                    <td><span className={`${styles.pill} ${stateTone(a)}`}>{a.state}</span></td>
                    <td className={styles.nowrap} style={{ fontSize: 12 }} title={when(a.openedAt)}>{whenShort(a.openedAt)}</td>
                    <td className={styles.nowrap} style={{ fontSize: 12 }}>{duration(a)}</td>
                    <td style={{ whiteSpace: "nowrap" }} className={styles.stickyEnd}>
                      {/* Stacked, so both actions stay inside the column instead of being pushed off the card. */}
                      <div className={styles.rowActions} style={{ flexDirection: "column", alignItems: "flex-start", gap: 4 }}>
                        {admin && a.state === "open" && (
                          <button type="button" className={styles.secondary} disabled={busy} onClick={() => ack.mutate(a.id)}>
                            {t("alerts.ack")}
                          </button>
                        )}
                        {admin && a.state !== "resolved" && (
                          <button type="button" className={styles.link} disabled={busy} onClick={() => silence.mutate(a.id)}>
                            {t("alerts.silence")}
                          </button>
                        )}
                        {(a.silencedUntil ?? 0) > 0 && <span className={styles.muted}>{t("alerts.silenced", { until: when(a.silencedUntil) })}</span>}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
