import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { acknowledgeAlert, checkAlerts, getAlerts, silenceAlert } from "../lib/client";
import { useMe } from "../auth/useMe";
import { getLang, useT, type Key } from "../i18n";
import { LoadError } from "../components/LoadError";
import { Skeleton } from "../components/Skeleton";
import { Badge } from "../components";
import { useEvents, useEventsConnected } from "../lib/events";
import styles from "../pages/Page.module.css";

/**
 * The health inbox on the dashboard (docs/ROADMAP.md Item 5). Everyone sees the open alerts; an administrator can also
 * acknowledge one, silence its delivery for a day, or ask for a check right now. Resolving is the poller's job: an
 * alert disappears when the next check no longer sees the problem.
 */
export function AlertsPanel() {
  const t = useT();
  const me = useMe();
  const admin = me.data?.role === "admin";
  const qc = useQueryClient();
  const connected = useEventsConnected(["alert"]);
  const q = useQuery({
    queryKey: ["alerts"],
    queryFn: ({ signal }) => getAlerts("open", signal),
    refetchInterval: connected ? false : 30_000,
    retry: false,
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ["alerts"] });
  // Same event as the Alerts page: a check, an ack or a silence from another tab re-reads the dashboard card at once;
  // the poll above stays as the fallback when the socket is down (docs/ROADMAP.md A-20).
  useEvents(["alert"], () => { void refresh(); });
  const check = useMutation({ mutationFn: checkAlerts, onSuccess: refresh });
  const ack = useMutation({ mutationFn: (id: number) => acknowledgeAlert(id), onSuccess: refresh });
  const silence = useMutation({ mutationFn: (id: number) => silenceAlert(id, 24), onSuccess: refresh });
  const busy = check.isPending || ack.isPending || silence.isPending;

  const when = (ms: number) =>
    new Date(ms).toLocaleString(getLang(), { month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit" });

  return (
    <section className={styles.card} aria-label={t("alerts.title")}>
      <div className={styles.row}>
        <h2 style={{ flex: 1 }}>{t("alerts.title")}</h2>
        {q.data && (
          <Badge tone={q.data.summary.critical > 0 ? "danger" : q.data.summary.open > 0 ? "warn" : "ok"}>
            {t("alerts.summary", { open: String(q.data.summary.open), acknowledged: String(q.data.summary.acknowledged) })}
          </Badge>
        )}
        {admin && (
          <button type="button" className={styles.secondary} disabled={busy} onClick={() => check.mutate()}>
            {check.isPending ? t("alerts.checking") : t("alerts.check")}
          </button>
        )}
      </div>
      <p className={styles.hint}>{t("alerts.hint")}</p>
      {q.isPending && <Skeleton lines={3} label={t("alerts.loading")} />}
      {q.isError && <LoadError message={t("alerts.failed")} onRetry={() => void q.refetch()} />}
      {ack.isError && <p className={styles.error} role="alert">{String((ack.error as Error).message)}</p>}
      {silence.isError && <p className={styles.error} role="alert">{String((silence.error as Error).message)}</p>}
      {check.data && (
        <p className={styles.muted} role="status">
          {t("alerts.checked", { opened: String(check.data.opened), resolved: String(check.data.resolved) })}
        </p>
      )}
      {q.data && q.data.items.length === 0 && <p className={styles.muted}>{t("alerts.empty")}</p>}
      {q.data && q.data.items.length > 0 && (
        <ul className={styles.list}>
          {q.data.items.map((a) => (
            <li key={a.id} className={styles.item}>
              <div className={styles.grow}>
                <b>{a.title}</b>
                <span className={styles.muted}>{a.rule} · {a.subject}{a.detail ? ` — ${a.detail}` : ""}</span>
              </div>
              <Badge tone={a.severity === "critical" ? "danger" : "warn"}>{a.severity === "critical" ? t("alerts.severityCritical") : t("alerts.severityWarning")}</Badge>
              <Badge tone={a.state === "open" ? "warn" : "ok"}>{t(`alerts.state.${a.state}` as Key)}</Badge>
              {(a.silencedUntil ?? 0) > 0 && <span className={styles.muted}>{t("alerts.silenced", { until: when(a.silencedUntil ?? 0) })}</span>}
              {admin && a.state === "open" && (
                <button type="button" className={styles.secondary} disabled={busy} onClick={() => ack.mutate(a.id)}>
                  {t("alerts.ack")}
                </button>
              )}
              {admin && (
                <button type="button" className={styles.link} disabled={busy} onClick={() => silence.mutate(a.id)}>
                  {t("alerts.silence")}
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
