import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { getStorageCapabilities, listDatasets, listDisks, listPools, scrubPool, setDiskMeta } from "../lib/api";
import styles from "../pages/Page.module.css";

const fmt = (n: number): string => {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
};

/** Disk Manager (docs/modules/storage.md): inventory with aliases/tags, pool health and datasets. */
export function DisksPage() {
  const t = useT();
  const qc = useQueryClient();
  const caps = useQuery({ queryKey: ["storage-caps"], queryFn: ({ signal }) => getStorageCapabilities(signal) });
  const disks = useQuery({ queryKey: ["disks"], queryFn: ({ signal }) => listDisks(signal) });
  const pools = useQuery({ queryKey: ["pools"], queryFn: ({ signal }) => listPools(signal) });
  const [openPool, setOpenPool] = useState("");
  const datasets = useQuery({
    queryKey: ["datasets", openPool], queryFn: ({ signal }) => listDatasets(openPool, signal), enabled: !!openPool,
  });
  const [error, setError] = useState("");

  useEffect(() => { document.title = `${t("disks.title")} · Yubeos`; }, [t]);

  const rename = async (id: string, current: string, tags: string[]) => {
    const alias = window.prompt(t("disks.aliasPrompt"), current);
    if (alias === null) return;
    try {
      await setDiskMeta(id, { alias, tags: tags.filter((x) => !["MAIN OS", "UNUSED", "FAILED"].includes(x) && !x.startsWith("POOL:")) });
      void qc.invalidateQueries({ queryKey: ["disks"] });
    } catch { setError(t("disks.loadFailed")); }
  };

  return (
    <section className={styles.page}>
      <h1>{t("disks.title")}</h1>
      {caps.data && !caps.data.canWrite && <p className={styles.notice} role="status">{t("disks.unavailable")}</p>}
      {error && <p className={styles.error} role="alert">{error}</p>}

      <h2>{t("disks.disks")}</h2>
      {disks.isPending && <div className={styles.card} aria-busy="true">{t("disks.loading")}</div>}
      {disks.isError && <p className={styles.error} role="alert">{t("disks.loadFailed")}</p>}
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
            {d.smartPassed === false && <span className={`${styles.pill} ${styles.warn}`}>SMART</span>}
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
            <button className={styles.secondary} onClick={() => setOpenPool(openPool === p.name ? "" : p.name)}>
              {t("disks.datasets")}
            </button>
            <button
              className={styles.secondary}
              disabled={!caps.data?.canWrite}
              onClick={() => void scrubPool(p.name).then(() => qc.invalidateQueries({ queryKey: ["pools"] })).catch(() => setError(t("disks.loadFailed")))}
            >
              {t("disks.scrub")}
            </button>
          </li>
        ))}
      </ul>

      {openPool && datasets.data && (
        <div className={styles.card}>
          <h3>{openPool}</h3>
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
              </li>
            ))}
          </ul>
        </div>
      )}
      {openPool && datasets.isError && <p className={styles.error} role="alert">{t("disks.loadFailed")}</p>}
    </section>
  );
}
