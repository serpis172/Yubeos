import { useEffect, useRef, type RefObject } from "react";
import { Terminal, type ITheme } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import "@xterm/xterm/css/xterm.css";
import { PING_INTERVAL_MS, terminalSocketUrl, type TerminalControl } from "./protocol";
import styles from "./TerminalPage.module.css";

export type ConnState = "connecting" | "live" | "reconnecting" | "ended";

interface Props {
  id: string;
  onState: (state: ConnState) => void;
  onExit: () => void;
  /** Filled with the "write to the shell" function while the session is mounted: the on-screen key bar uses it. */
  sendRef?: RefObject<((data: string) => void) | null>;
}

/** Colours come from the active theme tokens, so the terminal follows Appearance like every other surface. */
function readTheme(styles: CSSStyleDeclaration): ITheme {
  const pick = (name: string) => styles.getPropertyValue(name).trim();
  const theme: ITheme = {};
  const background = pick("--y-surface-1");
  const foreground = pick("--y-text");
  const cursor = pick("--y-accent");
  const selection = pick("--y-surface-2");
  if (background) theme.background = background;
  if (foreground) theme.foreground = foreground;
  if (cursor) theme.cursor = cursor;
  if (selection) theme.selectionBackground = selection;
  return theme;
}

/** About 40 s of backoff (0.5 s doubling up to 8 s) before a session that once worked is declared ended. */
const MAX_RECONNECTS = 8;

/**
 * One xterm.js instance bound to one session. Reconnects with backoff and resets the terminal on the replay
 * frame, so a reload/network blip never duplicates output (the server keeps a 1 MiB ring buffer).
 */
export function TerminalView({ id, onState, onExit, sendRef }: Props) {
  const host = useRef<HTMLDivElement>(null);
  // Callbacks in a ref: a parent re-render must not recreate the terminal (and lose scrollback).
  const cb = useRef({ onState, onExit });
  useEffect(() => { cb.current = { onState, onExit }; });

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const term = new Terminal({
      fontFamily: getComputedStyle(el).getPropertyValue("--y-font-mono").trim() || "monospace",
      fontSize: 13,
      lineHeight: 1.2,
      cursorBlink: true,
      scrollback: 10_000,
      theme: readTheme(getComputedStyle(el)),
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon());
    term.open(el);
    term.focus();
    try {
      fit.fit();
    } catch {
      /* hidden or zero-sized panel */
    }

    let ws: WebSocket | null = null;
    let retry = 0;
    let everOpened = false;
    let disposed = false;
    let exited = false;
    let reconnectTimer: number | undefined;
    let pingTimer: number | undefined;

    const send = (data: string) => {
      if (ws && ws.readyState === WebSocket.OPEN) ws.send(data);
    };
    if (sendRef) sendRef.current = send;
    const sendResize = () => send(JSON.stringify({ t: "resize", cols: term.cols, rows: term.rows } satisfies TerminalControl));

    const connect = () => {
      if (disposed) return;
      cb.current.onState(retry === 0 ? "connecting" : "reconnecting");
      const socket = new WebSocket(terminalSocketUrl(id));
      ws = socket;
      socket.binaryType = "arraybuffer";
      socket.onopen = () => {
        everOpened = true;
        retry = 0;
        cb.current.onState("live");
        sendResize();
        window.clearInterval(pingTimer);
        pingTimer = window.setInterval(() => send(JSON.stringify({ t: "ping" } satisfies TerminalControl)), PING_INTERVAL_MS);
      };
      socket.onmessage = (ev: MessageEvent<string | ArrayBuffer>) => {
        if (typeof ev.data === "string") {
          let msg: TerminalControl;
          try {
            msg = JSON.parse(ev.data) as TerminalControl;
          } catch {
            return;
          }
          if (msg.t === "replay") term.reset(); // re-attach: the replay replaces the screen, never appends to it
          else if (msg.t === "exit") {
            exited = true;
            cb.current.onState("ended");
            cb.current.onExit();
          } else if (msg.t === "dropped" && msg.bytes > 0) {
            term.write(`\r\n\x1b[33m[${msg.bytes} bytes dropped: this tab was too slow]\x1b[0m\r\n`);
          }
          return;
        }
        term.write(new Uint8Array(ev.data));
      };
      socket.onclose = () => {
        window.clearInterval(pingTimer);
        if (disposed || exited) return;
        // Consecutive failures only (retry resets on open): a session that is gone on the server (closed from another
        // tab, reaped when idle) must end here instead of "reconnecting" forever.
        if (retry >= (everOpened ? MAX_RECONNECTS : 3)) {
          cb.current.onState("ended");
          cb.current.onExit(); // refresh the session list: the tab shows as ended / disappears
          return;
        }
        cb.current.onState("reconnecting");
        reconnectTimer = window.setTimeout(connect, Math.min(8_000, 500 * 2 ** retry++));
      };
      socket.onerror = () => socket.close();
    };

    const data = term.onData((d) => send(d));
    const observer = new ResizeObserver(() => {
      try {
        fit.fit();
        sendResize();
      } catch {
        /* ignore */
      }
    });
    observer.observe(el);
    connect();

    return () => {
      disposed = true;
      window.clearTimeout(reconnectTimer);
      window.clearInterval(pingTimer);
      if (sendRef) sendRef.current = null;
      observer.disconnect();
      data.dispose();
      ws?.close();
      term.dispose();
    };
  }, [id, sendRef]);

  return <div ref={host} className={styles.host} />;
}
