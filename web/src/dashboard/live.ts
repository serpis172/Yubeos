import { useEffect, useMemo, useRef } from "react";
import { getMetricHistory, getMetricSnapshot, type MetricDevice } from "../lib/client";
import { MetricsStore, type Frame } from "./store";

const BACKOFF_MIN = 1000;
const BACKOFF_MAX = 15000;
const POLL_AFTER_FAILURES = 3;
const POLL_MS = 2000;

export interface LiveOptions {
  /** Test hook: how to build the WebSocket (default: same-origin /ws/metrics). */
  socketFactory?: (url: string) => WebSocket;
  /** History prefill selector for the cards on screen (`/metrics/history?series=...`); empty skips the prefill. */
  historySeries?: string;
}

function wsUrl(): string {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}/ws/metrics`;
}

/**
 * Series patterns for the cards the dashboard actually renders (A-E09): CPU only when a CPU card exists, memory for
 * the RAM card, network only for the visible interfaces (hidden ones stay out unless the user shows virtual
 * interfaces), GPU/disk only when those cards have devices, and system metrics for the System card.
 */
export function historySeriesFor(devices: Pick<MetricDevice, "kind" | "id" | "hidden">[], showVirtual: boolean): string {
  const patterns = new Set<string>();
  if (devices.some((d) => d.kind === "cpu")) patterns.add("cpu.*");
  patterns.add("mem.*");
  const nets = devices.filter((d) => d.kind === "net");
  const visibleNets = nets.filter((d) => showVirtual || !d.hidden);
  if (visibleNets.length > 0) {
    if (visibleNets.length === nets.length) patterns.add("net.*");
    else for (const d of visibleNets) patterns.add(`net.${d.id}.*`);
  }
  if (devices.some((d) => d.kind === "gpu")) patterns.add("gpu.*");
  if (devices.some((d) => d.kind === "disk")) patterns.add("disk.*");
  patterns.add("sys.*");
  return [...patterns].join(",");
}

/**
 * Feeds a MetricsStore: history prefill for the visible cards, then the WebSocket with exponential back-off; after
 * three failed attempts it degrades to polling /metrics/snapshot every 2 s (and keeps retrying the socket in between).
 */
export function useLiveMetrics(opts: LiveOptions = {}): MetricsStore {
  const store = useMemo(() => new MetricsStore(), []);
  const factory = useRef(opts.socketFactory);
  // Written after render, never during it: only connect() reads the factory, and it runs from an effect.
  useEffect(() => { factory.current = opts.socketFactory; });

  useEffect(() => {
    let closed = false;
    let ws: WebSocket | undefined;
    let retry: number | undefined;
    let poll: number | undefined;
    let failures = 0;
    let backoff = BACKOFF_MIN;
    const ac = new AbortController();

    const startPolling = () => {
      if (poll !== undefined) return;
      store.setConnection("polling");
      const tick = () => void getMetricSnapshot(ac.signal).then((s) => store.push({ t: s.t, v: s.values })).catch(() => {});
      tick();
      poll = window.setInterval(tick, POLL_MS);
    };
    const stopPolling = () => { if (poll !== undefined) { window.clearInterval(poll); poll = undefined; } };

    const connect = () => {
      if (closed) return;
      store.setConnection(poll === undefined ? (failures === 0 ? "connecting" : "reconnecting") : "polling");
      try {
        ws = factory.current ? factory.current(wsUrl()) : new WebSocket(wsUrl());
      } catch {
        fail();
        return;
      }
      ws.onopen = () => { failures = 0; backoff = BACKOFF_MIN; stopPolling(); store.setConnection("live"); };
      ws.onmessage = (e) => {
        try {
          const m = JSON.parse(String(e.data)) as Partial<Frame>;
          if (m.v && typeof m.t === "number") store.push(m as Frame);
        } catch { /* ignore malformed frames */ }
      };
      ws.onclose = () => { if (!closed) fail(); };
      ws.onerror = () => { /* onclose follows */ };
    };

    const fail = () => {
      failures++;
      if (failures >= POLL_AFTER_FAILURES) startPolling(); else store.setConnection("reconnecting");
      retry = window.setTimeout(connect, backoff);
      backoff = Math.min(backoff * 2, BACKOFF_MAX);
    };

    connect();
    return () => { closed = true; ac.abort(); window.clearTimeout(retry); stopPolling(); ws?.close(); };
  }, [store]);

  const historySeries = opts.historySeries;
  useEffect(() => {
    if (!historySeries) return;
    const ac = new AbortController();
    void getMetricHistory(historySeries, "5m", ac.signal).then((h) => {
      store.seed(Object.fromEntries(Object.entries(h.series).map(([k, p]) => [k, p.v])));
    }).catch(() => { /* live data still works without the prefill */ });
    return () => ac.abort();
  }, [store, historySeries]);

  return store;
}
