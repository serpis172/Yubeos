import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { auditExportUrl, getAudit, getUnitLogs, type AuditFilters } from "../lib/api";
import { getLang, useT } from "../i18n";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

const PAGE_SIZE = 50;

const blank: AuditFilters = { actor: "", action: "", from: "", to: "" };

/**
 * Read-only view of the hash-chained audit log (docs/ROADMAP.md Item 12, docs/SECURITY.md §7). There is no delete,
 * no edit and no "clear log": a tampered page shows a warning above the rows instead of disappearing.
 */
export function AuditPage() {
  const t = useT();
  useEffect(() => { document.title = `${t("audit.title")} · Yubeos`; }, [t]);

  const [draft, setDraft] = useState<AuditFilters>(blank);
  const [applied, setApplied] = useState<AuditFilters>(blank);
  const [cursor, setCursor] = useState("");
  const q = useQuery({
    queryKey: ["audit", applied, cursor],
    queryFn: ({ signal }) => getAudit({ ...applied, cursor, limit: PAGE_SIZE }, signal),
    retry: false,
  });

  // The inputs are `datetime-local` (local wall clock); the API wants RFC 3339.
  const rfc3339 = (v?: string) => (v ? new Date(v).toISOString() : "");
  const apply = (e: React.FormEvent) => {
    e.preventDefault();
    setCursor("");
    setApplied({ ...draft, from: rfc3339(draft.from), to: rfc3339(draft.to) });
  };
  const reset = () => { setDraft(blank); setApplied(blank); setCursor(""); };
  const set = (key: keyof AuditFilters) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setDraft((d) => ({ ...d, [key]: e.target.value }));

  const fmt = (ms: number) => new Date(ms).toLocaleString(getLang(), {
    year: "numeric", month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit",
  });

  return (
    <div className={styles.page}>
      <h1>{t("audit.title")}</h1>
      <section className={styles.card} aria-label={t("audit.title")}>
        <p className={styles.hint}>{t("audit.hint")}</p>
        <form className={styles.row} onSubmit={apply} role="search">
          <div className={styles.field}>
            <label htmlFor="audit-actor">{t("audit.actor")}</label>
            <input id="audit-actor" value={draft.actor} onChange={set("actor")} maxLength={80} />
          </div>
          <div className={styles.field}>
            <label htmlFor="audit-action">{t("audit.action")}</label>
            <input id="audit-action" value={draft.action} onChange={set("action")} maxLength={80} placeholder={t("audit.actionPlaceholder")} />
          </div>
          <div className={styles.field}>
            <label htmlFor="audit-from">{t("audit.from")}</label>
            <input id="audit-from" type="datetime-local" value={draft.from} onChange={set("from")} />
          </div>
          <div className={styles.field}>
            <label htmlFor="audit-to">{t("audit.to")}</label>
            <input id="audit-to" type="datetime-local" value={draft.to} onChange={set("to")} />
          </div>
          <div className={styles.row}>
            <button type="submit" className={styles.button}>{t("audit.apply")}</button>
            <button type="button" className={styles.secondary} onClick={reset}>{t("audit.reset")}</button>
          </div>
        </form>
        <div className={styles.row}>
          <a className={styles.secondary} href={auditExportUrl(applied, "ndjson")} download>{t("audit.exportNdjson")}</a>
          <a className={styles.secondary} href={auditExportUrl(applied, "csv")} download>{t("audit.exportCsv")}</a>
        </div>
      </section>

      {q.isPending && <SkeletonTable rows={6} cols={5} label={t("audit.loading")} />}
      {q.isError && <LoadError message={t("audit.failed")} onRetry={() => void q.refetch()} />}
      {q.data && (
        <section className={styles.card} aria-label={t("audit.entries")}>
          {!q.data.chain.ok && (
            <p className={styles.error} role="alert">
              {t("audit.chainBroken")} {q.data.chain.error}
            </p>
          )}
          {q.data.chain.ok && q.data.items.length > 0 && (
            <p className={styles.muted}>{t("audit.chainOk", { count: String(q.data.chain.checked) })}</p>
          )}
          {q.data.items.length === 0 ? (
            <p className={styles.muted}>{t("audit.empty")}</p>
          ) : (
            <div style={{ overflowX: "auto" }}>
              <table className={styles.table}>
                <thead>
                  <tr>
                    <th scope="col">{t("audit.time")}</th>
                    <th scope="col">{t("audit.actor")}</th>
                    <th scope="col">{t("audit.action")}</th>
                    <th scope="col">{t("audit.target")}</th>
                    <th scope="col">{t("audit.result")}</th>
                    <th scope="col">{t("audit.ip")}</th>
                  </tr>
                </thead>
                <tbody>
                  {q.data.items.map((row) => (
                    <tr key={row.id}>
                      <td>{fmt(row.ts)}</td>
                      <td>{row.actor || "—"}{row.role ? ` (${row.role})` : ""}</td>
                      <td>{row.action}</td>
                      <td>{row.target || "—"}</td>
                      <td>
                        <span className={`${styles.pill} ${row.result === "ok" ? styles.ok : row.result === "denied" ? styles.warn : styles.fail}`}>
                          {row.result}
                        </span>
                      </td>
                      <td>{row.ip || "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <div className={styles.row}>
            {cursor && (
              <button type="button" className={styles.secondary} onClick={() => setCursor("")}>{t("audit.first")}</button>
            )}
            {q.data.nextCursor && (
              <button type="button" className={styles.button} onClick={() => setCursor(q.data.nextCursor ?? "")}>{t("audit.next")}</button>
            )}
          </div>
        </section>
      )}

      <UnitLogsCard />
    </div>
  );
}

const LOG_UNITS = ["yubeosd", "yubeos-priv", "yubeos-userd"] as const;

/**
 * The second half of Item 12: the recent lines of one Yubeos unit, read through the helper with a fixed journalctl
 * command. Read-only and capped; the journal itself lives in systemd, so this is a window, not a store.
 */
function UnitLogsCard() {
  const t = useT();
  const [unit, setUnit] = useState<string>(LOG_UNITS[0]);
  const load = useMutation({ mutationFn: (u: string) => getUnitLogs(u, 200) });

  return (
    <section className={styles.card} aria-label={t("audit.logs")}>
      <h2>{t("audit.logs")}</h2>
      <p className={styles.hint}>{t("audit.logsHint")}</p>
      <div className={styles.row}>
        <div className={styles.field}>
          <label htmlFor="log-unit">{t("audit.unit")}</label>
          <select id="log-unit" value={unit} onChange={(e) => setUnit(e.target.value)}>
            {LOG_UNITS.map((u) => <option key={u} value={u}>{u}</option>)}
          </select>
        </div>
        <button type="button" className={styles.button} disabled={load.isPending} onClick={() => load.mutate(unit)}>
          {load.isPending ? t("audit.loading") : t("audit.loadLogs")}
        </button>
      </div>
      {load.isError && <LoadError message={t("audit.logFailed")} onRetry={() => load.mutate(unit)} />}
      {load.data && load.data.lines.length === 0 && <p className={styles.muted}>{t("audit.logEmpty")}</p>}
      {load.data && load.data.lines.length > 0 && (
        <pre className={styles.logs}>{load.data.lines.join("\n")}</pre>
      )}
    </section>
  );
}
