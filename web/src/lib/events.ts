import { useEffect, useRef } from "react";

/** The topics GET /ws/events accepts (internal/events). */
export type EventTopic = "job" | "alert" | "addon" | "drift";

export interface ServerEvent {
  topic: string;
  data?: unknown;
  count?: number;
}

/** A frame that carries news: `hello` opens the stream and `dropped` says a slow reader lost frames. */
export function isServerEvent(msg: ServerEvent): boolean {
  return msg.topic !== "hello" && msg.topic !== "dropped" && msg.topic !== "";
}

/**
 * Follows GET /ws/events and calls `onEvent` for every frame of the given topics (docs/ROADMAP.md A-20).
 *
 * It is a hint, not the source of truth: the caller re-reads the API when an event arrives and keeps its polling as the
 * fallback, so a closed socket, a sleeping laptop or a dropped frame costs one refresh interval, never a wrong number.
 * The socket reconnects with a backoff (1 s, doubling, 30 s at most) until the component unmounts.
 */
export function useEvents(topics: EventTopic[], onEvent: (event: ServerEvent) => void, enabled = true): void {
  const handler = useRef(onEvent);
  // Written from an effect, never during render: a new callback must not tear down a healthy socket.
  useEffect(() => { handler.current = onEvent; }, [onEvent]);
  const key = topics.join(",");

  useEffect(() => {
    if (!enabled) return;
    let ws: WebSocket | null = null;
    let timer: number | undefined;
    let stopped = false;
    let backoff = 1000;
    const open = () => {
      if (stopped) return;
      const scheme = window.location.protocol === "https:" ? "wss" : "ws";
      ws = new WebSocket(`${scheme}://${window.location.host}/ws/events?topics=${encodeURIComponent(key)}`);
      ws.onopen = () => { backoff = 1000; };
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(String(ev.data)) as ServerEvent;
          if (isServerEvent(msg)) handler.current(msg);
        } catch { /* a frame that is not JSON is not an event */ }
      };
      ws.onerror = () => { ws?.close(); };
      ws.onclose = () => {
        if (stopped) return;
        timer = window.setTimeout(open, backoff);
        backoff = Math.min(backoff * 2, 30_000);
      };
    };
    open();
    return () => {
      stopped = true;
      if (timer) window.clearTimeout(timer);
      ws?.close();
    };
  }, [key, enabled]);
}
