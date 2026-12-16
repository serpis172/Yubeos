import { useCallback, useEffect, useRef, useSyncExternalStore } from "react";

/** The topics GET /ws/events accepts (internal/events). */
export type EventTopic = "job" | "alert" | "addon" | "drift";

/** Every topic, for a page that re-reads when anything changes. One socket carries the whole set. */
export const ALL_TOPICS: EventTopic[] = ["job", "alert", "addon", "drift"];

export interface ServerEvent {
  topic: string;
  data?: unknown;
  count?: number;
}

/** A frame that carries news: `hello` opens the stream and `dropped` says a slow reader lost frames. */
export function isServerEvent(msg: ServerEvent): boolean {
  return msg.topic !== "hello" && msg.topic !== "dropped" && msg.topic !== "";
}

type Listener = (event: ServerEvent) => void;

interface Channel {
  listeners: Set<Listener>;
  ws: WebSocket | null;
  timer: number | undefined;
  backoff: number;
  open: boolean;
}

// One socket per topic set per tab: several components ask for the same topics, and the server allows a handful of
// WebSocket connections per account (maxWSPerUser in internal/api). Ref-counted: the last unsubscribe closes it.
const channels = new Map<string, Channel>();
const statusSubs = new Map<string, Set<() => void>>();

const topicKey = (topics: EventTopic[]): string => [...topics].sort().join(",");

function notifyStatus(key: string): void {
  statusSubs.get(key)?.forEach((cb) => cb());
}

function openChannel(key: string, ch: Channel): void {
  if (channels.get(key) !== ch) return;
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(`${scheme}://${window.location.host}/ws/events?topics=${encodeURIComponent(key)}`);
  ch.ws = ws;
  ws.onopen = () => {
    if (ch.ws !== ws) return;
    ch.backoff = 1000;
    ch.open = true;
    notifyStatus(key);
  };
  ws.onmessage = (ev) => {
    if (channels.get(key) !== ch) return;
    try {
      const msg = JSON.parse(String(ev.data)) as ServerEvent;
      if (!isServerEvent(msg)) return;
      for (const listener of [...ch.listeners]) listener(msg);
    } catch { /* a frame that is not JSON is not an event */ }
  };
  ws.onerror = () => { if (ch.ws === ws) ws.close(); };
  ws.onclose = () => {
    if (channels.get(key) !== ch || ch.ws !== ws) return;
    ch.ws = null;
    if (ch.open) {
      ch.open = false;
      notifyStatus(key);
    }
    if (ch.timer !== undefined) return;
    const wait = ch.backoff;
    ch.backoff = Math.min(ch.backoff * 2, 30_000);
    ch.timer = window.setTimeout(() => {
      ch.timer = undefined;
      openChannel(key, ch);
    }, wait);
  };
}

function subscribe(key: string, listener: Listener): () => void {
  let ch = channels.get(key);
  if (!ch) {
    ch = { listeners: new Set(), ws: null, timer: undefined, backoff: 1000, open: false };
    channels.set(key, ch);
  }
  ch.listeners.add(listener);
  if (!ch.ws && ch.timer === undefined) openChannel(key, ch);
  return () => {
    const cur = channels.get(key);
    if (!cur) return;
    cur.listeners.delete(listener);
    if (cur.listeners.size > 0) return;
    channels.delete(key);
    if (cur.timer !== undefined) window.clearTimeout(cur.timer);
    const ws = cur.ws;
    cur.ws = null;
    if (cur.open) {
      cur.open = false;
      notifyStatus(key);
    }
    ws?.close();
  };
}

function addStatusListener(key: string, cb: () => void): () => void {
  let set = statusSubs.get(key);
  if (!set) {
    set = new Set();
    statusSubs.set(key, set);
  }
  set.add(cb);
  return () => {
    const cur = statusSubs.get(key);
    if (!cur) return;
    cur.delete(cb);
    if (cur.size === 0) statusSubs.delete(key);
  };
}

/**
 * Follows GET /ws/events and calls `onEvent` for every frame of the given topics (docs/ROADMAP.md A-20).
 *
 * It is a hint, not the source of truth: the caller re-reads the API when an event arrives and keeps its polling as the
 * fallback when `useEventsConnected` reports a closed socket, so a sleeping laptop or a dropped frame costs one refresh
 * interval, never a wrong number. The socket reconnects with a backoff (1 s, doubling, 30 s at most) until no component
 * follows that topic set any more.
 */
export function useEvents(topics: EventTopic[], onEvent: (event: ServerEvent) => void, enabled = true): void {
  const handler = useRef(onEvent);
  // Written from an effect, never during render: a new callback must not tear down a healthy socket.
  useEffect(() => { handler.current = onEvent; }, [onEvent]);
  const key = topicKey(topics);

  useEffect(() => {
    if (!enabled || key === "") return;
    const listener: Listener = (event) => handler.current(event);
    return subscribe(key, listener);
  }, [key, enabled]);
}

/**
 * Whether the shared /ws/events socket for these topics is open. A query uses it to keep its polling only as the
 * fallback: while the stream is up an event re-reads the data, and when the socket is down the poll takes over.
 */
export function useEventsConnected(topics: EventTopic[]): boolean {
  const key = topicKey(topics);
  const subscribeStatus = useCallback((cb: () => void) => addStatusListener(key, cb), [key]);
  const snapshot = useCallback(() => channels.get(key)?.open ?? false, [key]);
  return useSyncExternalStore(subscribeStatus, snapshot);
}
