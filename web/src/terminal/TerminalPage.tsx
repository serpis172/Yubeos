import { useCallback, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, createTerminalSession, killTerminalSession, listTerminalSessions, type TerminalSession } from "../lib/client";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useMe } from "../auth/useMe";
import { useT, type Key } from "../i18n";
import { ALL_TOPICS, useEvents, useEventsConnected } from "../lib/events";
import { RecordingsButton } from "./Recordings";
import { TerminalView, type ConnState } from "./TerminalView";
import styles from "./TerminalPage.module.css";

const EMPTY: TerminalSession[] = [];
const COLS = 120;
const ROWS = 32;
// Tab names survive a reload (A-11): keyed by session id in localStorage, like the theme preferences. Session ids are
// random and scoped to the signed-in account, so another account never sees or reuses one.
const NAMES_KEY = "yubeos.terminal.names";

function readNames(): Record<string, string> {
  try {
    const raw = localStorage.getItem(NAMES_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: Record<string, string> = {};
    for (const [id, name] of Object.entries(parsed)) if (typeof name === "string" && name.trim()) out[id] = name;
    return out;
  } catch { return {}; }
}

function writeNames(names: Record<string, string>): void {
  try { localStorage.setItem(NAMES_KEY, JSON.stringify(names)); } catch { /* storage unavailable */ }
}

const stateKey: Record<ConnState, "terminal.connecting" | "terminal.live" | "terminal.reconnecting" | "terminal.ended"> = {
  connecting: "terminal.connecting",
  live: "terminal.live",
  reconnecting: "terminal.reconnecting",
  ended: "terminal.ended",
};

export function TerminalPage() {
  return (
    <StepUpProvider>
      <TerminalPageInner />
    </StepUpProvider>
  );
}

const cancelled = (e: unknown): boolean => e instanceof Error && e.message === "cancelled";

/**
 * The on-screen key bar (docs/UI-DESIGN.md §1, A-M12). A phone keyboard has no Escape, Tab or Control, and a full
 * Ctrl modifier would need to hold the next keystroke: the bar sends the sequences people actually need instead.
 */
const KEYS: { id: string; label: Key; text: string; data: string }[] = [
  { id: "esc", label: "terminal.keyEsc", text: "Esc", data: "\u001b" },
  { id: "tab", label: "terminal.keyTab", text: "Tab", data: "\t" },
  { id: "ctrl-c", label: "terminal.keyCtrlC", text: "^C", data: "\u0003" },
  { id: "ctrl-d", label: "terminal.keyCtrlD", text: "^D", data: "\u0004" },
  { id: "ctrl-z", label: "terminal.keyCtrlZ", text: "^Z", data: "\u001a" },
  { id: "left", label: "terminal.keyLeft", text: "←", data: "\u001b[D" },
  { id: "up", label: "terminal.keyUp", text: "↑", data: "\u001b[A" },
  { id: "down", label: "terminal.keyDown", text: "↓", data: "\u001b[B" },
  { id: "right", label: "terminal.keyRight", text: "→", data: "\u001b[C" },
];

function TerminalPageInner() {
  const t = useT();
  	const stepUp = useStepUp(); // from a remote address the server asks for a recent second factor first
	const me = useMe();
	const qc = useQueryClient();
  const skipBlur = useRef(false);
  const sendRef = useRef<((data: string) => void) | null>(null);
  const connected = useEventsConnected(ALL_TOPICS);
  const sessions = useQuery({
    queryKey: ["terminal-sessions"],
    queryFn: ({ signal }) => listTerminalSessions(false, signal),
    refetchInterval: connected ? false : 20_000,
    retry: false,
  });
  useEvents(ALL_TOPICS, () => { void qc.invalidateQueries({ queryKey: ["terminal-sessions"] }); });
  const items = sessions.data?.items ?? EMPTY;
  const forbidden = sessions.error instanceof ApiError && sessions.error.status === 403;

  const [picked, setActive] = useState<string | null>(null);
  const [conn, setConn] = useState<ConnState>("connecting");
  const [names, setNames] = useState<Record<string, string>>(readNames);
  const [renaming, setRenaming] = useState<string | null>(null);
  // The open tab is derived, not stored: a session that left the list falls back to the first one.
  const active = picked && items.some((s) => s.id === picked) ? picked : (items[0]?.id ?? null);

  const create = useMutation({
    mutationFn: () => stepUp(() => createTerminalSession(COLS, ROWS)),
    onSuccess: (session) => {
      setActive(session.id);
      void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
    },
  });

  const kill = useMutation({
    mutationFn: (id: string) => stepUp(() => killTerminalSession(id)),
    onSuccess: (_data, id) => {
      setNames((prev) => {
        const next = { ...prev };
        delete next[id];
        writeNames(next);
        return next;
      });
      if (active === id) setActive(null);
      void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
    },
  });

  // Enter and blur both commit, Escape cancels: unmounting the focused input may or may not fire blur (browser
  // dependent), so the outcome must not depend on it.
  const commitRename = (id: string, index: number, raw: string) => {
    const name = raw.trim();
    setNames((prev) => {
      const next = { ...prev, [id]: name || `${t("terminal.tab")} ${index + 1}` };
      writeNames(next);
      return next;
    });
    setRenaming(null);
  };

  const handleState = useCallback((state: ConnState) => setConn(state), []);
  const handleExit = useCallback(() => {
    void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
  }, [qc]);

  const current = items.find((s) => s.id === active) ?? null;
  const label = (s: TerminalSession, i: number) => names[s.id] ?? `${t("terminal.tab")} ${i + 1}`;
  const createError = create.error && !cancelled(create.error) ? (create.error instanceof ApiError ? create.error.message : t("terminal.createFailed")) : "";

  return (
    <div className={styles.page}>
      <div className={styles.top}>
        <h1>{t("terminal.title")}</h1>
        <div className={styles.tools}>
          			{me.data?.role === "admin" && <RecordingsButton />}
			<span className={styles.state} data-state={current ? conn : "ended"} role="status">
            {t(stateKey[current ? conn : "ended"])}
          </span>
          <button type="button" className={styles.newButton} onClick={() => create.mutate()} disabled={create.isPending || forbidden}>
            {create.isPending ? t("terminal.starting") : t("terminal.new")}
          </button>
        </div>
      </div>

      {forbidden && <p className={styles.notice} role="alert">{t("terminal.disabled")}</p>}
      {createError && !forbidden && <p className={styles.notice} role="alert">{createError}</p>}

      {/* Each tab carries its own close button, so this is a group of toggle buttons, not the ARIA tabs pattern
          (a tablist may hold tabs only, and a nested control inside a tab is not reachable). */}
      <div className={styles.tabs} role="group" aria-label={t("terminal.title")}>
        {items.map((s, i) =>
          renaming === s.id ? (
            <form
              key={s.id}
              className={styles.tab}
              onSubmit={(e) => {
                e.preventDefault();
                skipBlur.current = true;
                commitRename(s.id, i, (e.currentTarget.elements[0] as HTMLInputElement).value);
              }}
            >
              <input
                className={styles.rename}
                aria-label={t("terminal.rename")}
                ref={(el) => el?.focus()}
                defaultValue={label(s, i)}
                onBlur={(e) => {
                  if (skipBlur.current) { skipBlur.current = false; return; }
                  commitRename(s.id, i, e.target.value);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Escape") { skipBlur.current = true; setRenaming(null); }
                }}
              />
            </form>
          ) : (
            <div key={s.id} className={styles.tab} data-active={s.id === active}>
              <button
                type="button"
                aria-pressed={s.id === active}
                className={styles.tabButton}
                title={t("terminal.renameHint")}
                onClick={() => setActive(s.id)}
                onDoubleClick={() => setRenaming(s.id)}
              >
                {label(s, i)}
                {s.exited && <span className={styles.exited}> · {t("terminal.exited")}</span>}
              </button>
              <button type="button" className={styles.close} aria-label={t("terminal.close")} onClick={() => kill.mutate(s.id)}>
                ×
              </button>
            </div>
          ),
        )}
        {sessions.isPending && <span className={styles.empty}>{t("shell.loading")}</span>}
        {!sessions.isPending && items.length === 0 && !forbidden && <span className={styles.empty}>{t("terminal.empty")}</span>}
      </div>

      <div className={styles.keybar} role="toolbar" aria-label={t("terminal.keys")} data-hidden={!current}>
        {KEYS.map((k) => (
          <button key={k.id} type="button" className={styles.key} aria-label={t(k.label)} title={t(k.label)}
                  disabled={!current} onClick={() => sendRef.current?.(k.data)}>
            {k.text}
          </button>
        ))}
      </div>

      {current ? (
        <div className={styles.term}>
          <TerminalView key={current.id} id={current.id} onState={handleState} onExit={handleExit} sendRef={sendRef} />
        </div>
      ) : (
        <div className={styles.term}>
          <p className={styles.empty}>{t("terminal.noTab")}</p>
        </div>
      )}
    </div>
  );
}
