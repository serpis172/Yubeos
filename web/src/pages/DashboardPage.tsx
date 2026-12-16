import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertsPanel } from "../alerts/AlertsPanel";
import { CpuCard, DisksCard, GpuCard, NetCard, RamCard, SystemCard } from "../dashboard/cards";
import { useLiveMetrics, type LiveOptions } from "../dashboard/live";
import { useConnection } from "../dashboard/store";
import styles from "../dashboard/Dashboard.module.css";
import { useT } from "../i18n";
import { getMetricCatalog } from "../lib/client";
import { ALL_TOPICS, useEvents, useEventsConnected } from "../lib/events";
import { Badge } from "../components";
import { usePrefs } from "../prefs/PrefsProvider";

const CONN = { live: "dash.live", connecting: "dash.connecting", reconnecting: "dash.reconnecting", polling: "dash.polling" } as const;

export function DashboardPage({ live }: { live?: LiveOptions }) {
  const t = useT();
  const { units, temperature, layout, setLayout } = usePrefs();
  const [showVirtual, setShowVirtual] = useState(false);
  const qc = useQueryClient();
  const connected = useEventsConnected(ALL_TOPICS);
  const catalog = useQuery({ queryKey: ["metric-catalog"], queryFn: ({ signal }) => getMetricCatalog(signal), refetchInterval: connected ? false : 30_000 });
  useEvents(ALL_TOPICS, () => { void qc.invalidateQueries({ queryKey: ["metric-catalog"] }); });
  useEffect(() => { document.title = `${t("dash.title")} · Yubeos`; }, [t]);

  const devices = useMemo(() => catalog.data?.devices ?? [], [catalog.data]);
  // Track which series families and network interfaces have already been prefetched so toggling virtual interfaces
  // requests only the newly visible ones (A-E15) instead of re-downloading every interface's history.
  const requestedRef = useRef<{ families: Set<string>; nets: Set<string> }>({ families: new Set(), nets: new Set() });
  /* eslint-disable react-hooks/refs -- tracking which series have already been prefetched across renders */
  const historySeries = useMemo(() => {
    if (!catalog.data) return "";
    const req = requestedRef.current;
    const patterns = new Set<string>();
    if (devices.some((d) => d.kind === "cpu") && !req.families.has("cpu")) { patterns.add("cpu.*"); req.families.add("cpu"); }
    if (!req.families.has("mem")) { patterns.add("mem.*"); req.families.add("mem"); }
    const nets = devices.filter((d) => d.kind === "net");
    const visibleNets = nets.filter((d) => showVirtual || !d.hidden);
    const newNets = visibleNets.filter((d) => !req.nets.has(d.id));
    if (newNets.length > 0) {
      const allVisibleNow = visibleNets.length === nets.length;
      const allNew = newNets.length === visibleNets.length;
      if (allVisibleNow && allNew && req.nets.size === 0) {
        patterns.add("net.*");
        visibleNets.forEach((d) => req.nets.add(d.id));
      } else {
        for (const d of newNets) { patterns.add(`net.${d.id}.*`); req.nets.add(d.id); }
      }
    }
    if (devices.some((d) => d.kind === "gpu") && !req.families.has("gpu")) { patterns.add("gpu.*"); req.families.add("gpu"); }
    if (devices.some((d) => d.kind === "disk") && !req.families.has("disk")) { patterns.add("disk.*"); req.families.add("disk"); }
    if (!req.families.has("sys")) { patterns.add("sys.*"); req.families.add("sys"); }
    return [...patterns].join(",");
  }, [catalog.data, devices, showVirtual]);
  /* eslint-enable react-hooks/refs */
  const store = useLiveMetrics({ ...live, historySeries });
  const connection = useConnection(store);
  const stale = connection === "reconnecting";
  const common = { store, units, temp: temperature, stale };
  const [announcement, setAnnouncement] = useState("");
  const cpus = useMemo(() => devices.filter((d) => d.kind === "cpu"), [devices]);
  const nets = useMemo(() => devices.filter((d) => d.kind === "net" && (showVirtual || !d.hidden)), [devices, showVirtual]);
  const gpus = useMemo(() => devices.filter((d) => d.kind === "gpu"), [devices]);
  const disks = useMemo(() => devices.filter((d) => d.kind === "disk"), [devices]);
  const problems = useMemo(() => (catalog.data?.providers ?? []).filter((p) => !p.ok), [catalog.data]);
  const hasVirtual = useMemo(() => devices.some((d) => d.kind === "net" && d.hidden), [devices]);

  // Phase 2d: cards are identified by stable keys and ordered by the saved profile layout.
  const cards = useMemo(() => {
    const list: { key: string; wide?: boolean; node: ReactNode }[] = [];
    cpus.forEach((d) => list.push({ key: `cpu:${d.id}`, node: <CpuCard {...common} device={d} /> }));
    list.push({ key: "ram", node: <RamCard {...common} /> });
    gpus.forEach((d) => list.push({ key: `gpu:${d.id}`, node: <GpuCard {...common} device={d} /> }));
    nets.forEach((d) => list.push({ key: `net:${d.id}`, node: <NetCard {...common} device={d} /> }));
    list.push({ key: "disks", wide: true, node: <DisksCard {...common} devices={disks} /> });
    list.push({ key: "system", wide: true, node: <SystemCard {...common} /> });
    return list;
  // eslint-disable-next-line react-hooks/exhaustive-deps -- common is rebuilt each frame by design
  }, [cpus, gpus, nets, disks]);

  const ordered = useMemo(() => {
    const pos = new Map(layout.map((k, i) => [k, i]));
    return [...cards].sort((a, b) => (pos.get(a.key) ?? cards.length) - (pos.get(b.key) ?? cards.length));
  }, [cards, layout]);
  const moveCard = useCallback((key: string, delta: number) => {
    const keys = ordered.map((c) => c.key);
    const from = keys.indexOf(key);
    const to = from + delta;
    if (from < 0 || to < 0 || to >= keys.length) return;
    const next = [...keys];
    const a = next[from]!; const b = next[to]!; next[from] = b; next[to] = a;
    setLayout(next);
    setAnnouncement(t("dash.cardMoved"));
  }, [ordered, setLayout, t]);
  const resetLayout = useCallback(() => {
    setLayout([]);
    setAnnouncement(t("dash.layoutReset"));
  }, [setLayout, t]);
  const [dragging, setDragging] = useState("");
  const move = (from: string, to: string) => {
    const keys = ordered.map((c) => c.key).filter((k) => k !== from);
    const at = keys.indexOf(to);
    keys.splice(at < 0 ? keys.length : at, 0, from);
    setLayout(keys);
  };

  return (
    <div className={styles.page}>
      <div className={styles.top}>
        <h1>{t("dash.title")}</h1>
        <div className={styles.tools}>
          {hasVirtual && (
            <label className={styles.check}>
              <input type="checkbox" checked={showVirtual} onChange={(e) => setShowVirtual(e.target.checked)} />
              {t("dash.showVirtual")}
            </label>
          )}
          <button type="button" className={styles.resetLayout} onClick={resetLayout}>{t("dash.resetLayout")}</button>
          <Badge role="status" tone={connection === "live" ? "ok" : "warn"}>{t(CONN[connection])}</Badge>
        </div>
      </div>

      {problems.map((p) => <p key={p.name} className={styles.notice} role="status">{t("dash.providerDown", { name: p.name, reason: p.reason ?? "" })}</p>)}

      <AlertsPanel />

      {catalog.isPending && <div className={styles.skeleton} aria-busy="true" />}
      {catalog.isError && <p className={styles.notice} role="alert">{t("sec.loadFailed")}</p>}

      <div className={styles.grid}>
        {ordered.map((c, index) => (
          <div
            key={c.key}
            className={`${styles.slot} ${c.wide ? styles.wide : ""} ${dragging === c.key ? styles.dragging : ""}`}
            draggable
            title={t("dash.drag")}
            onDragStart={(e) => {
              setDragging(c.key);
              e.dataTransfer.effectAllowed = "move";
              try { e.dataTransfer.setData("text/plain", c.key); } catch { /* Firefox needs a payload */ }
            }}
            onDragOver={(e) => { if (dragging) e.preventDefault(); }}
            onDrop={(e) => { e.preventDefault(); if (dragging && dragging !== c.key) move(dragging, c.key); setDragging(""); }}
            onDragEnd={() => setDragging("")}
          >
            <div className={styles.cardTools}>
              <button type="button" className={styles.moveButton} aria-label={t("dash.moveUp")} disabled={index === 0} onClick={() => moveCard(c.key, -1)}>↑</button>
              <button type="button" className={styles.moveButton} aria-label={t("dash.moveDown")} disabled={index === ordered.length - 1} onClick={() => moveCard(c.key, 1)}>↓</button>
            </div>
            {c.node}
          </div>
        ))}
      </div>
      <div className={styles.srOnly} aria-live="polite" aria-atomic="true">{announcement}</div>
      <p className={styles.muted}>{t("dash.layoutHint")}</p>
    </div>
  );
}
