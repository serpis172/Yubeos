/** Frames of /ws/terminal/{id} (docs/modules/terminal.md §2). Binary frames are raw PTY bytes. */
export type TerminalControl =
  | { t: "resize"; cols: number; rows: number }
  | { t: "ping" }
  | { t: "pong" }
  | { t: "replay"; bytes: number }
  | { t: "dropped"; bytes: number }
  | { t: "exit"; code?: number };

export const PING_INTERVAL_MS = 20_000;

/** The WebSocket URL for a session, on the origin the page was served from (no separate host/proxy). */
export function terminalSocketUrl(id: string, loc: Pick<Location, "protocol" | "host"> = window.location): string {
  const proto = loc.protocol === "https:" ? "wss" : "ws";
  return `${proto}://${loc.host}/ws/terminal/${encodeURIComponent(id)}`;
}
