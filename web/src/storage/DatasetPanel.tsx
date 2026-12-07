import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  applyPolicies, createSnapshot, deletePolicy, destroySnapshot, getJob, listPolicies, listSnapshots, rollbackSnapshot, setPolicy,
  type SnapshotPolicy,
} from "../lib/api";
import { getLang, useT } from "../i18n";
import styles from "../pages/Page.module.css";

const fmt = (n: number): string => {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
};

/**
 * Snapshots and retention for one dataset (docs/ROADMAP.md Item 6). Rollback and delete need the full
 * `dataset@snapshot` typed, exactly like the server does; the policy keeps only `yubeos-auto-*` snapshots, so a manual
 * one is never pruned.
 */
export function DatasetPanel({ dataset, admin, onChanged }: { dataset: string; admin: boolean; onChanged: () => void }) {
  const t = useT();
  const qc = useQueryClient();
  const [error, setError] = useState("");
  const [hourly, setHourly] = useState(0);
  const [daily, setDaily] = useState(0);
  const [weekly, setWeekly] = useState(0);
  const [jobId, setJobId] = useState("");

  const snaps = useQuery({ queryKey: ["snapshots", dataset], queryFn: ({ signal }) => listSnapshots(dataset, signal) });
  const policies = useQuery({ queryKey: ["policies"], queryFn: ({ signal }) => listPolicies(signal) });
  const policy = policies.data?.items.find((p) => p.dataset === dataset);
  useEffect(() => {
    setHourly(policy?.hourly ?? 0);
    setDaily(policy?.daily ?? 0);
    setWeekly(policy?.weekly ?? 0);
  }, [policy?.hourly, policy?.daily, policy?.weekly]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["snapshots", dataset] });
    void qc.invalidateQueries({ queryKey: ["policies"] });
    onChanged();
  };
  const fail = (e: unknown) => setError((e as Error).message);

  const take = useMutation({ mutationFn: (name: string) => createSnapshot(dataset, name), onSuccess: refresh, onError: fail });
  const roll = useMutation({
    mutationFn: (v: { name: string; typed: string }) => rollbackSnapshot(dataset, v.name, v.typed), onSuccess: refresh, onError: fail,
  });
  const drop = useMutation({
    mutationFn: (v: { name: string; typed: string }) => destroySnapshot(dataset, v.name, v.typed), onSuccess: refresh, onError: fail,
  });
  const save = useMutation({ mutationFn: (p: SnapshotPolicy) => setPolicy(p), onSuccess: refresh, onError: fail });
  const remove = useMutation({ mutationFn: () => deletePolicy(dataset), onSuccess: refresh, onError: fail });
  const applyNow = useMutation({
    mutationFn: () => applyPolicies(),
    onSuccess: (r) => { setError(""); setJobId(r.jobId); },
    onError: fail,
  });
  const activeJob = useQuery({
    queryKey: ["job", jobId], queryFn: ({ signal }) => getJob(jobId, signal), enabled: jobId !== "",
    refetchInterval: (q) => (q.state.data && q.state.data.state !== "queued" && q.state.data.state !== "running" ? false : 2000),
  });
  const busy = take.isPending || roll.isPending || drop.isPending || save.isPending || remove.isPending;

  const newSnapshot = () => {
    const name = window.prompt(t("disks.snapshotName"), "");
    if (name === null) return;
    setError("");
    take.mutate(name.trim());
  };
  const confirmed = (action: "rollback" | "destroy", name: string) => {
    const typed = window.prompt(t("disks.typeSnapshot", { name: `${dataset}@${name}` }), "");
    if (typed === null) return;
    setError("");
    if (action === "rollback") roll.mutate({ name, typed });
    else drop.mutate({ name, typed });
  };

  return (
    <div className={styles.panel}>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {admin && (
        <div className={styles.row}>
          <button type="button" className={styles.secondary} disabled={busy} onClick={newSnapshot}>{t("disks.snapshotCreate")}</button>
        </div>
      )}
      {snaps.isError && <p className={styles.error} role="alert">{t("disks.actionFailed")}</p>}
      {snaps.data && snaps.data.items.length === 0 && <p className={styles.muted}>{t("disks.snapshotEmpty")}</p>}
      {snaps.data && snaps.data.items.length > 0 && (
        <ul className={styles.list}>
          {snaps.data.items.map((s) => (
            <li key={s.name} className={styles.item}>
              <div className={styles.grow}>
                <b>{s.snapshot}</b>
                <span className={styles.muted}>
                  {new Date(s.creation * 1000).toLocaleString(getLang(), { dateStyle: "medium", timeStyle: "short" })}
                  {s.usedBytes ? ` · ${fmt(s.usedBytes)}` : ""}
                </span>
              </div>
              {admin && (
                <>
                  <button type="button" className={styles.secondary} disabled={busy} onClick={() => confirmed("rollback", s.snapshot)}>
                    {t("disks.snapshotRollback")}
                  </button>
                  <button type="button" className={styles.danger} disabled={busy} onClick={() => confirmed("destroy", s.snapshot)}>
                    {t("disks.snapshotDelete")}
                  </button>
                </>
              )}
            </li>
          ))}
        </ul>
      )}

      {admin && (
        <div className={styles.row}>
          <div className={styles.field}>
            <label htmlFor={`p-h-${dataset}`}>{t("disks.policyHourly")}</label>
            <input id={`p-h-${dataset}`} type="number" min={0} max={168} value={hourly}
              onChange={(e) => setHourly(Math.max(0, Math.min(168, Number(e.target.value) || 0)))} />
          </div>
          <div className={styles.field}>
            <label htmlFor={`p-d-${dataset}`}>{t("disks.policyDaily")}</label>
            <input id={`p-d-${dataset}`} type="number" min={0} max={168} value={daily}
              onChange={(e) => setDaily(Math.max(0, Math.min(168, Number(e.target.value) || 0)))} />
          </div>
          <div className={styles.field}>
            <label htmlFor={`p-w-${dataset}`}>{t("disks.policyWeekly")}</label>
            <input id={`p-w-${dataset}`} type="number" min={0} max={168} value={weekly}
              onChange={(e) => setWeekly(Math.max(0, Math.min(168, Number(e.target.value) || 0)))} />
          </div>
        </div>
      )}
      {admin && (
        <div className={styles.row}>
          <button type="button" className={styles.button} disabled={busy}
            onClick={() => { setError(""); save.mutate({ dataset, hourly, daily, weekly }); }}>
            {t("disks.policySave")}
          </button>
          {policy && (
            <button type="button" className={styles.secondary} disabled={busy} onClick={() => { setError(""); remove.mutate(); }}>
              {t("disks.policyRemove")}
            </button>
          )}
          {policy && (
            <button type="button" className={styles.secondary} disabled={busy || applyNow.isPending}
              onClick={() => applyNow.mutate()}>
              {applyNow.isPending ? t("disks.policyApplying") : t("disks.policyApply")}
            </button>
          )}
          <span className={styles.muted}>{t("disks.policyHint")}</span>
        </div>
      )}
      {save.isSuccess && <p className={styles.muted} role="status">{t("disks.policySaved")}</p>}
      {activeJob.data && (
        <p className={styles.muted} role="status">
          {t("disks.policyJob", { state: activeJob.data.state, message: activeJob.data.message || activeJob.data.error || "" })}
        </p>
      )}
    </div>
  );
}
