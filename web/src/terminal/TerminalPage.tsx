import { useCallback, useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, createTerminalSession, killTerminalSession, listTerminalSessions, type TerminalSession } from "../lib/api";
import { useT } from "../i18n";
import { TerminalView, type ConnState } from "./TerminalView";
import styles from "./TerminalPage.module.css";

const EMPTY: TerminalSession[] = [];
const COLS = 120;
const ROWS = 32;

const stateKey: Record<ConnState, "terminal.connecting" | "terminal.live" | "terminal.reconnecting" | "terminal.ended"> = {
  connecting: "terminal.connecting",
  live: "terminal.live",
  reconnecting: "terminal.reconnecting",
  ended: "terminal.ended",
};

export function TerminalPage() {
  const t = useT();
  const qc = useQueryClient();
  const sessions = useQuery({
    queryKey: ["terminal-sessions"],
    queryFn: ({ signal }) => listTerminalSessions(false, signal),
    refetchInterval: 20_000,
    retry: false,
  });
  const items = sessions.data?.items ?? EMPTY;
  const forbidden = sessions.error instanceof ApiError && sessions.error.status === 403;

  const [active, setActive] = useState<string | null>(null);
  const [conn, setConn] = useState<ConnState>("connecting");
  const [names, setNames] = useState<Record<string, string>>({});
  const [renaming, setRenaming] = useState<string | null>(null);

  useEffect(() => {
    if (items.length === 0) {
      if (active !== null) setActive(null);
      return;
    }
    if (!active || !items.some((s) => s.id === active)) setActive(items[0]!.id);
  }, [items, active]);

  const create = useMutation({
    mutationFn: () => createTerminalSession(COLS, ROWS),
    onSuccess: (session) => {
      setActive(session.id);
      void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
    },
  });

  const kill = useMutation({
    mutationFn: (id: string) => killTerminalSession(id),
    onSuccess: (_data, id) => {
      setNames((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
      if (active === id) setActive(null);
      void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
    },
  });

  const handleState = useCallback((state: ConnState) => setConn(state), []);
  const handleExit = useCallback(() => {
    void qc.invalidateQueries({ queryKey: ["terminal-sessions"] });
  }, [qc]);

  const current = items.find((s) => s.id === active) ?? null;
  const label = (s: TerminalSession, i: number) => names[s.id] ?? `${t("terminal.tab")} ${i + 1}`;
  const createError = create.error instanceof ApiError ? create.error.message : create.error ? t("terminal.createFailed") : "";

  return (
    <div className={styles.page}>
      <div className={styles.top}>
        <h1>{t("terminal.title")}</h1>
        <div className={styles.tools}>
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

      <div className={styles.tabs} role="tablist" aria-label={t("terminal.title")}>
        {items.map((s, i) =>
          renaming === s.id ? (
            <form
              key={s.id}
              className={styles.tab}
              onSubmit={(e) => {
                e.preventDefault();
                setRenaming(null);
              }}
            >
              <input
                className={styles.rename}
                aria-label={t("terminal.rename")}
                ref={(el) => el?.focus()}
                defaultValue={label(s, i)}
                onBlur={(e) => {
                  const name = e.target.value.trim();
                  setNames((n) => ({ ...n, [s.id]: name || `${t("terminal.tab")} ${i + 1}` }));
                  setRenaming(null);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Escape") setRenaming(null);
                }}
              />
            </form>
          ) : (
            <div key={s.id} className={styles.tab} data-active={s.id === active}>
              <button
                type="button"
                role="tab"
                aria-selected={s.id === active}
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

      {current ? (
        <div className={styles.term}>
          <TerminalView key={current.id} id={current.id} onState={handleState} onExit={handleExit} />
        </div>
      ) : (
        <div className={styles.term}>
          <p className={styles.empty}>{t("terminal.noTab")}</p>
        </div>
      )}
    </div>
  );
}
