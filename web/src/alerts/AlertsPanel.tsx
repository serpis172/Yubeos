import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { acknowledgeAlert, checkAlerts, getAlerts, silenceAlert } from "../lib/api";
import { useMe } from "../auth/useMe";
import { getLang, useT } from "../i18n";
import { LoadError } from "../components/LoadError";
import { Skeleton } from "../components/Skeleton";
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
  const q = useQuery({
    queryKey: ["alerts"],
    queryFn: ({ signal }) => getAlerts("open", signal),
    refetchInterval: 30_000,
    retry: false,
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ["alerts"] });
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
          <span className={`${styles.pill} ${q.data.summary.critical > 0 ? styles.fail : q.data.summary.open > 0 ? styles.warn : styles.ok}`}>
            {t("alerts.summary", { open: String(q.data.summary.open), acknowledged: String(q.data.summary.acknowledged) })}
          </span>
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
              <span className={`${styles.pill} ${a.severity === "critical" ? styles.fail : styles.warn}`}>{a.severity}</span>
              <span className={`${styles.pill} ${a.state === "open" ? styles.warn : styles.ok}`}>{a.state}</span>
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
