import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../auth/useMe";
import { useT, type Key } from "../i18n";
import { ApiError, cancelJob, listJobs, startBackup, type Job } from "../lib/client";
import { useToast } from "../components/Toast";
import { Badge, type BadgeTone } from "../components";
import { useEvents, useEventsConnected } from "../lib/events";
import styles from "./JobsTray.module.css";

/** A job is worth polling while it runs; a finished one only changes when someone starts a new job. */
const isActive = (job: Job): boolean => job.state === "queued" || job.state === "running";

/** One tone per job state, so the tray and the System page draw the same colour for the same state. */
const JOB_TONE: Record<string, BadgeTone> = {
  queued: "warn", running: "info", succeeded: "ok", failed: "danger", cancelled: "warn",
};

/**
 * The jobs tray (docs/ROADMAP.md follow-ups): the registry behind GET /api/v1/jobs is admin-only, so the button is
 * drawn only for an administrator. It polls while the page is open, which is the only way a tray can show a job that
 * another tab started.
 */
export function JobsTray() {
  const t = useT();
  const me = useMe();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const admin = me.data?.role === "admin";

  const connected = useEventsConnected(["job"]);
  const jobs = useQuery({
    queryKey: ["jobs"],
    queryFn: ({ signal }) => listJobs("", 20, signal),
    enabled: admin,
    retry: false,
    // The socket is the normal path; the poll takes over only while it is closed (or on a daemon older than A-20).
    refetchInterval: (query) => (connected ? false : (query.state.data?.items ?? []).some(isActive) ? 3_000 : 15_000),
  });

  // A job started in another tab arrives on /ws/events, so the tray refetches at once instead of waiting for its poll.
  useEvents(["job"], () => { void qc.invalidateQueries({ queryKey: ["jobs"] }); }, admin);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open]);

  useJobToasts(jobs.data?.items ?? [], toast.push);

  if (!admin) return null;
  const items = jobs.data?.items ?? [];
  const active = items.filter(isActive).length;

  const backup = async () => {
    setError("");
    try { await startBackup(); await qc.invalidateQueries({ queryKey: ["jobs"] }); }
    catch (e) { setError(e instanceof ApiError ? e.message : t("jobs.cancelFailed")); }
  };

  const cancel = async (id: string) => {
    setError("");
    try { await cancelJob(id); await qc.invalidateQueries({ queryKey: ["jobs"] }); }
    catch (e) { setError(e instanceof ApiError ? e.message : t("jobs.cancelFailed")); }
  };

  return (
    <div className={styles.wrap}>
      <button type="button" className={styles.trigger} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        {t("jobs.trigger")}
        {active > 0 && <span className={styles.badge} aria-hidden="true">{active}</span>}
        {active > 0 && <span className={styles.srOnly}>{`${active} ${t("jobs.state.running")}`}</span>}
      </button>
      {open && (
        <div className={styles.panel} role="dialog" aria-modal="false" aria-label={t("jobs.title")}>
          <div className={styles.head}>
            <strong>{t("jobs.title")}</strong>
            <button type="button" className={styles.close} aria-label={t("jobs.close")} onClick={() => setOpen(false)}>×</button>
          </div>
          <p className={styles.hint}>{t("jobs.hint")}</p>
          <button type="button" className={styles.backup} onClick={() => void backup()}>{t("jobs.backupNow")}</button>
          {jobs.isError && <p className={styles.error} role="alert">{t("jobs.unavailable")}</p>}
          {error && <p className={styles.error} role="alert">{error}</p>}
          {jobs.data && items.length === 0 && <p className={styles.empty}>{t("jobs.empty")}</p>}
          {items.length > 0 && (
            <ul className={styles.list}>
              {items.map((job) => (
                <li key={job.id} className={styles.item}>
                  <div className={styles.row}>
                    <b>{job.kind}</b>
                    <Badge tone={JOB_TONE[job.state] ?? "neutral"}>{t(`jobs.state.${job.state ?? ""}` as Key)}</Badge>
                  </div>
                  <progress className={styles.bar} max={100} value={Math.round(job.progress * 100)} aria-label={job.kind} />
                  <div className={styles.row}>
                    <span className={styles.meta}>
                      {job.error ? job.error : job.message ?? ""}
                      {job.actor ? ` · ${job.actor}` : ""}
                    </span>
                    {isActive(job) && (
                      <button type="button" className={styles.cancel} onClick={() => void cancel(job.id)}>{t("jobs.cancel")}</button>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * Announces a job that reached a final state since the previous poll (A-16): the tray may be closed, and the user may be
 * on another page, so the change also goes to a toast. The first list only records the state, so opening a page does not
 * replay the history of every finished job.
 */
function useJobToasts(items: Job[], push: (text: string, kind?: "info" | "success" | "error") => void) {
  const t = useT();
  const known = useRef(new Map<string, Job["state"]>());

  useEffect(() => {
    const next = new Map<string, Job["state"]>();
    for (const job of items) {
      const before = known.current.get(job.id);
      const wasRunning = before === "queued" || before === "running";
      if (wasRunning && !isActive(job)) {
        if (job.state === "succeeded") push(t("toast.jobDone", { kind: job.kind }), "success");
        else if (job.state === "failed") push(t("toast.jobFailed", { kind: job.kind }), "error");
        else if (job.state === "cancelled") push(t("toast.jobCancelled", { kind: job.kind }), "info");
      }
      next.set(job.id, job.state);
    }
    known.current = next;
  }, [items, push, t]);
}
