import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  applyPolicies, createSnapshot, deletePolicy, destroySnapshot, diffSnapshot, getJob, listPolicies, listSnapshots, restoreSnapshotFile,
  rollbackSnapshot, setPolicy, type SnapshotPolicy,
} from "../lib/client";
import { getLang, useT } from "../i18n";
import { Field } from "../components";
import { useEvents, useEventsConnected } from "../lib/events";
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
  const [policyDraft, setPolicyDraft] = useState<{ hourly?: number; daily?: number; weekly?: number }>({});
  const [jobId, setJobId] = useState("");
  const [browse, setBrowse] = useState("");
  const [restored, setRestored] = useState("");

  const snaps = useQuery({ queryKey: ["snapshots", dataset], queryFn: ({ signal }) => listSnapshots(dataset, signal) });
  const policies = useQuery({ queryKey: ["policies"], queryFn: ({ signal }) => listPolicies(signal) });
  const policy = policies.data?.items.find((p) => p.dataset === dataset);
  // The stored policy is the default; a field the administrator edits is kept in the draft.
  const hourly = policyDraft.hourly ?? policy?.hourly ?? 0;
  const daily = policyDraft.daily ?? policy?.daily ?? 0;
  const weekly = policyDraft.weekly ?? policy?.weekly ?? 0;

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
  const diff = useQuery({
    queryKey: ["snapshotDiff", dataset, browse],
    queryFn: ({ signal }) => diffSnapshot(dataset, browse, signal),
    enabled: browse !== "",
  });
  const restore = useMutation({
    mutationFn: (v: { name: string; path: string; typed: string }) => restoreSnapshotFile(dataset, v.name, v.path, v.typed),
    onSuccess: (r) => {
      setError("");
      setRestored(r.path);
      void qc.invalidateQueries({ queryKey: ["snapshotDiff", dataset, r.snapshot] });
      refresh();
    },
    onError: fail,
  });
  const save = useMutation({ mutationFn: (p: SnapshotPolicy) => setPolicy(p), onSuccess: refresh, onError: fail });
  const remove = useMutation({ mutationFn: () => deletePolicy(dataset), onSuccess: refresh, onError: fail });
  const applyNow = useMutation({
    mutationFn: () => applyPolicies(),
    onSuccess: (r) => { setError(""); setJobId(r.jobId); },
    onError: fail,
  });
  const connected = useEventsConnected(["job"]);
  const activeJob = useQuery({
    queryKey: ["job", jobId], queryFn: ({ signal }) => getJob(jobId, signal), enabled: jobId !== "",
    refetchInterval: (q) => (connected || (q.state.data && q.state.data.state !== "queued" && q.state.data.state !== "running") ? false : 2000),
  });
  // A job state change arrives on /ws/events; the 2 s poll above covers a closed socket.
  useEvents(["job"], () => { void qc.invalidateQueries({ queryKey: ["job", jobId] }); }, jobId !== "");
  const busy = take.isPending || roll.isPending || drop.isPending || save.isPending || remove.isPending || restore.isPending;

  const changeKind = (kind: string): string => {
    switch (kind) {
      case "added": return t("disks.changeAdded");
      case "removed": return t("disks.changeRemoved");
      case "renamed": return t("disks.changeRenamed");
      default: return t("disks.changeModified");
    }
  };
  const restoreFile = (name: string, path: string) => {
    const typed = window.prompt(t("disks.typeSnapshot", { name: `${dataset}@${name}` }), "");
    if (typed === null) return;
    setError("");
    setRestored("");
    restore.mutate({ name, path, typed });
  };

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
                  <button type="button" className={styles.secondary} disabled={busy}
                    onClick={() => { setError(""); setRestored(""); setBrowse(browse === s.snapshot ? "" : s.snapshot); }}>
                    {t("disks.snapshotFiles")}
                  </button>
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

      {admin && browse !== "" && (
        <div className={styles.panel}>
          <div className={styles.row}>
            <b className={styles.grow}>{t("disks.snapshotFilesTitle", { name: browse })}</b>
            <button type="button" className={styles.secondary} onClick={() => setBrowse("")}>{t("disks.snapshotFilesClose")}</button>
          </div>
          <p className={styles.muted}>{t("disks.snapshotFilesHint")}</p>
          {diff.isError && <p className={styles.error} role="alert">{t("disks.actionFailed")}</p>}
          {diff.data && diff.data.items.length === 0 && <p className={styles.muted}>{t("disks.snapshotFilesEmpty")}</p>}
          {diff.data && diff.data.items.length > 0 && (
            <ul className={styles.list}>
              {diff.data.items.map((c) => (
                <li key={`${c.kind}:${c.path}`} className={styles.item}>
                  <div className={styles.grow}>
                    <span className={styles.muted}>{changeKind(c.kind)} </span>
                    <b>{c.path}</b>
                    {c.to ? <span className={styles.muted}> → {c.to}</span> : null}
                  </div>
                  <button type="button" className={styles.secondary} disabled={busy || c.kind === "added"}
                    onClick={() => restoreFile(browse, c.path)}>
                    {t("disks.snapshotRestoreFile")}
                  </button>
                </li>
              ))}
            </ul>
          )}
          {restored && <p className={styles.muted} role="status">{t("disks.snapshotRestoreDone", { path: restored })}</p>}
        </div>
      )}

      {admin && (
        <div className={styles.row}>
          <Field label={t("disks.policyHourly")} htmlFor={`p-h-${dataset}`}>
            <input id={`p-h-${dataset}`} type="number" min={0} max={168} value={hourly}
              onChange={(e) => setPolicyDraft((cur) => ({ ...cur, hourly: Math.max(0, Math.min(168, Number(e.target.value) || 0)) }))} />
          </Field>
          <Field label={t("disks.policyDaily")} htmlFor={`p-d-${dataset}`}>
            <input id={`p-d-${dataset}`} type="number" min={0} max={168} value={daily}
              onChange={(e) => setPolicyDraft((cur) => ({ ...cur, daily: Math.max(0, Math.min(168, Number(e.target.value) || 0)) }))} />
          </Field>
          <Field label={t("disks.policyWeekly")} htmlFor={`p-w-${dataset}`}>
            <input id={`p-w-${dataset}`} type="number" min={0} max={168} value={weekly}
              onChange={(e) => setPolicyDraft((cur) => ({ ...cur, weekly: Math.max(0, Math.min(168, Number(e.target.value) || 0)) }))} />
          </Field>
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
