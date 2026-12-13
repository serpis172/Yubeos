import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../auth/useMe";
import { useT } from "../i18n";
import {
  createDataset, destroyDataset, exportPool, getStorageCapabilities, listDatasets, listDisks, listPools, renameDataset,
  scrubPool, setDataset, setDiskMeta,
} from "../lib/api";
import { DatasetPanel } from "./DatasetPanel";
import { LoadError } from "../components/LoadError";
import { Skeleton } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

const fmt = (n: number): string => {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
};

const GiB = 1024 ** 3;

/** Disk Manager (docs/modules/storage.md): inventory, pool health, datasets, snapshots and their retention. */
export function DisksPage() {
  const t = useT();
  const qc = useQueryClient();
  const me = useMe();
  const admin = me.data?.role === "admin";
  const caps = useQuery({ queryKey: ["storage-caps"], queryFn: ({ signal }) => getStorageCapabilities(signal) });
  const disks = useQuery({ queryKey: ["disks"], queryFn: ({ signal }) => listDisks(signal) });
  const pools = useQuery({ queryKey: ["pools"], queryFn: ({ signal }) => listPools(signal) });
  const [openPool, setOpenPool] = useState("");
  const [openDataset, setOpenDataset] = useState("");
  const datasets = useQuery({
    queryKey: ["datasets", openPool], queryFn: ({ signal }) => listDatasets(openPool, signal), enabled: !!openPool,
  });
  const [error, setError] = useState("");

  useEffect(() => { document.title = `${t("disks.title")} · Yubeos`; }, [t]);

  const refreshDatasets = () => {
    void qc.invalidateQueries({ queryKey: ["datasets", openPool] });
    void qc.invalidateQueries({ queryKey: ["pools"] });
  };
  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); refreshDatasets(); } catch (e) { setError((e as Error).message); }
  };

  const rename = async (id: string, current: string, tags: string[]) => {
    const alias = window.prompt(t("disks.aliasPrompt"), current);
    if (alias === null) return;
    try {
      await setDiskMeta(id, { alias, tags: tags.filter((x) => !["MAIN OS", "UNUSED", "FAILED"].includes(x) && !x.startsWith("POOL:")) });
      void qc.invalidateQueries({ queryKey: ["disks"] });
    } catch { setError(t("disks.loadFailed")); }
  };

  const addDataset = () => {
    const name = window.prompt(t("disks.datasetName"), "");
    if (name === null || name.trim() === "") return;
    const quota = window.prompt(t("disks.quotaGiB"), "0");
    if (quota === null) return;
    const gib = Number(quota) || 0;
    void act(() => createDataset({ pool: openPool, name: name.trim(), quotaBytes: gib > 0 ? gib * GiB : 0 }));
  };

  const editQuota = (dataset: string, current: number) => {
    const quota = window.prompt(t("disks.quotaGiB"), String(Math.round(current / GiB)));
    if (quota === null) return;
    const gib = Number(quota) || 0;
    void act(() => setDataset({ dataset, quotaBytes: gib > 0 ? gib * GiB : 0 }));
  };

  const renameDatasetTo = (dataset: string) => {
    const to = window.prompt(t("disks.renameTo"), dataset);
    if (to === null || to.trim() === "" || to.trim() === dataset) return;
    const typed = window.prompt(t("disks.typeDataset", { name: dataset }), "");
    if (typed === null) return;
    void act(() => renameDataset(dataset, to.trim(), typed));
  };

  const removeDataset = (dataset: string) => {
    const typed = window.prompt(t("disks.typeDataset", { name: dataset }), "");
    if (typed === null) return;
    const recursive = window.confirm(t("disks.recursive"));
    void act(() => destroyDataset(dataset, typed, recursive));
  };

  // Exporting never deletes data: the pool disappears from this host until it is imported again, so the operator
  // types the pool name instead of confirming a destructive dialog.
  const exportP = (pool: string) => {
    const typed = window.prompt(t("disks.typePool", { name: pool }), "");
    if (typed === null) return;
    void act(() => exportPool(pool, typed));
  };

  return (
    <section className={styles.page}>
      <h1>{t("disks.title")}</h1>
      {caps.data && !caps.data.canWrite && <p className={styles.notice} role="status">{t("disks.unavailable")}</p>}
      {error && <p className={styles.error} role="alert">{error}</p>}

      <h2>{t("disks.disks")}</h2>
      {disks.isPending && <div className={styles.card} aria-busy="true"><Skeleton lines={5} label={t("disks.loading")} tall /></div>}
      {disks.isError && <LoadError message={t("disks.loadFailed")} onRetry={() => void disks.refetch()} />}
      {disks.data?.items.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("disks.empty")}</p></div>}

      <ul className={styles.list}>
        {(disks.data?.items ?? []).map((d) => (
          <li key={d.id} className={styles.item}>
            <div className={styles.grow}>
              <strong>{d.alias || d.model || d.device}</strong>
              <span className={styles.muted}>
                {d.type} · {fmt(Number(d.sizeBytes))} · {d.device}
                {d.pool ? ` · ${t("disks.pool")}: ${d.pool}` : ""}
                {d.temperatureC ? ` · ${d.temperatureC} °C` : ""}
              </span>
              <span className={styles.muted}>{d.tags.join(" · ")}</span>
            </div>
            {d.smartPassed === false && <span className={`${styles.pill} ${styles.fail}`}>{t("disks.smartFailed")}</span>}
            <button className={styles.secondary} onClick={() => void rename(d.id, d.alias ?? "", d.tags)}>{t("disks.alias")}</button>
          </li>
        ))}
      </ul>

      <h2>{t("disks.pools")}</h2>
      <ul className={styles.list}>
        {(pools.data?.items ?? []).map((p) => (
          <li key={p.name} className={styles.item}>
            <div className={styles.grow}>
              <strong>{p.name}</strong>
              <span className={styles.muted}>
                {fmt(Number(p.allocatedBytes))} / {fmt(Number(p.sizeBytes))} · {p.capacityPct}% · {p.health}
                {p.scan ? ` · ${p.scan}` : ""}
              </span>
            </div>
            <span className={`${styles.pill} ${p.health === "ONLINE" ? styles.ok : styles.warn}`}>{p.health}</span>
            <button className={styles.secondary} onClick={() => { setOpenPool(openPool === p.name ? "" : p.name); setOpenDataset(""); }}>
              {t("disks.datasets")}
            </button>
            <button
              className={styles.secondary}
              disabled={!caps.data?.canWrite}
              onClick={() => void scrubPool(p.name).then(() => qc.invalidateQueries({ queryKey: ["pools"] })).catch(() => setError(t("disks.loadFailed")))}
            >
              {t("disks.scrub")}
            </button>
            {admin && (
              <button className={styles.secondary} disabled={!caps.data?.canWrite} onClick={() => exportP(p.name)}>
                {t("disks.export")}
              </button>
            )}
          </li>
        ))}
      </ul>

      {openPool && datasets.data && (
        <div className={styles.card}>
          <div className={styles.row}>
            <h3 style={{ flex: 1 }}>{openPool}</h3>
            {admin && <button className={styles.secondary} onClick={addDataset}>{t("disks.newDataset")}</button>}
          </div>
          <ul className={styles.list}>
            {datasets.data.items.map((ds) => (
              <li key={ds.name} className={styles.item}>
                <div className={styles.grow}>
                  <strong>{ds.name}</strong>
                  <span className={styles.muted}>
                    {ds.mountpoint || ds.type} · {fmt(Number(ds.usedBytes))}
                    {Number(ds.quotaBytes) > 0 ? ` · ${t("disks.quota")}: ${fmt(Number(ds.quotaBytes))}` : ""}
                    {ds.compression ? ` · ${ds.compression}` : ""}
                  </span>
                </div>
                <button className={styles.secondary} onClick={() => setOpenDataset(openDataset === ds.name ? "" : ds.name)}>
                  {t("disks.snapshots")}
                </button>
                {admin && (
                  <>
                    <button className={styles.secondary} onClick={() => editQuota(ds.name, Number(ds.quotaBytes))}>{t("disks.setQuota")}</button>
                    <button className={styles.secondary} onClick={() => renameDatasetTo(ds.name)}>{t("disks.renameDataset")}</button>
                    <button className={styles.danger} onClick={() => removeDataset(ds.name)}>{t("disks.destroyDataset")}</button>
                  </>
                )}
                {openDataset === ds.name && (
                  <div style={{ flexBasis: "100%" }}>
                    <DatasetPanel dataset={ds.name} admin={admin} onChanged={refreshDatasets} />
                  </div>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      {openPool && datasets.isError && <LoadError message={t("disks.loadFailed")} onRetry={() => void datasets.refetch()} />}
    </section>
  );
}
