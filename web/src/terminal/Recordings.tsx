import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Terminal, type ITheme } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { getRecording, listRecordings } from "../lib/api";
import { useFocusTrap } from "../lib/useFocusTrap";
import { useT } from "../i18n";
import styles from "./TerminalPage.module.css";

/** Colours follow the active theme, like the live terminal. */
function themeOf(el: HTMLElement): ITheme {
  const s = getComputedStyle(el);
  const pick = (name: string) => s.getPropertyValue(name).trim();
  const theme: ITheme = {};
  if (pick("--y-surface-1")) theme.background = pick("--y-surface-1");
  if (pick("--y-text")) theme.foreground = pick("--y-text");
  if (pick("--y-accent")) theme.cursor = pick("--y-accent");
  return theme;
}

type CastEvent = [number, string, string];

/** Parses the output events of an asciicast v2 file; the server already removed the keystrokes. */
function parseCast(text: string): CastEvent[] {
  const out: CastEvent[] = [];
  const lines = text.split("\n");
  for (let i = 1; i < lines.length; i++) {
    const line = lines[i]!.trim();
    if (!line) continue;
    try {
      const ev = JSON.parse(line) as unknown;
      if (Array.isArray(ev) && ev.length === 3 && typeof ev[0] === "number" && ev[1] === "o" && typeof ev[2] === "string") {
        out.push(ev as CastEvent);
      }
    } catch {
      /* a truncated last line (session still running) is normal */
    }
  }
  return out;
}

/** Plays one transcript into a read-only xterm. Long idle gaps are shortened so a session stays watchable. */
function Player({ name }: { name: string }) {
  const t = useT();
  const host = useRef<HTMLDivElement>(null);
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  const [run, setRun] = useState(0);

  useEffect(() => {
    let alive = true;
    // The caller mounts one Player per recording (key=name), so empty state is the initial state.
    getRecording(name)
      .then((body) => { if (alive) setText(body); })
      .catch(() => { if (alive) setError(t("terminal.recordingsLoadFailed")); });
    return () => { alive = false; };
  }, [name, t]);

  useEffect(() => {
    const el = host.current;
    if (!el || !text) return;
    		const mono = getComputedStyle(el).getPropertyValue("--y-font-mono").trim() || "monospace";
		const term = new Terminal({ fontFamily: mono, fontSize: 12, lineHeight: 1.15, scrollback: 5000, disableStdin: true, theme: themeOf(el) });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    try { fit.fit(); } catch { /* hidden */ }
    const events = parseCast(text);
    let timer: number | undefined;
    let i = 0;
    let last = 0;
    const step = () => {
      			if (i >= events.length) return;
      const [at, , data] = events[i++]!;
      const wait = Math.min(1200, Math.max(0, at - last) * 1000);
      last = at;
      timer = window.setTimeout(() => {
        term.write(data);
        step();
      }, wait);
    };
    step();
    return () => {
      window.clearTimeout(timer);
      term.dispose();
    };
  }, [text, run]);

  return (
    <div className={styles.recPlayerWrap}>
      {error && <p className={styles.notice} role="alert">{error}</p>}
      {!error && !text && <p className={styles.empty}>{t("shell.loading")}</p>}
      <div ref={host} className={styles.recPlayer} />
      {text && (
        <button type="button" className={styles.newButton} onClick={() => setRun((r) => r + 1)}>
          {t("terminal.recordingsReplay")}
        </button>
      )}
    </div>
  );
}

/**
 * Recording playback for administrators (docs/modules/terminal.md §6, TD-034). The list is metadata; opening the
 * transcript needs a recent second factor and the server removes the keystroke events.
 */
export function RecordingsButton() {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState("");
  const list = useQuery({
    queryKey: ["terminal-recordings"],
    queryFn: ({ signal }) => listRecordings(signal),
    enabled: open,
    retry: false,
  });

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open]);

  const trap = useFocusTrap<HTMLDivElement>(open);

  return (
    <>
      <button type="button" className={styles.recButton} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        {t("terminal.recordings")}
      </button>
      {open && (
        <div ref={trap} tabIndex={-1} className={styles.recModal} role="dialog" aria-modal="true" aria-label={t("terminal.recordings")}>
          <div className={styles.recHead}>
            <strong>{t("terminal.recordings")}</strong>
            <button type="button" className={styles.close} aria-label={t("terminal.recordingsClose")} onClick={() => setOpen(false)}>×</button>
          </div>
          <p className={styles.recHint}>{t("terminal.recordingsHint")}</p>
          {list.isError && <p className={styles.notice} role="alert">{t("terminal.recordingsUnavailable")}</p>}
          {list.data && !list.data.enabled && <p className={styles.notice}>{t("terminal.recordingsDisabled")}</p>}
          {list.data && list.data.items.length === 0 && <p className={styles.empty}>{t("terminal.recordingsEmpty")}</p>}
          {list.data && list.data.items.length > 0 && (
            <ul className={styles.recList}>
              {list.data.items.map((r) => (
                <li key={r.name} className={styles.recItem}>
                  <button type="button" className={styles.recItemButton} onClick={() => setSelected(r.name)} aria-pressed={selected === r.name}>
                    <span>{r.name}</span>
                    <span className={styles.recMeta}>
                      {new Date(r.modifiedAt).toLocaleString()} · {Math.max(1, Math.round(r.size / 1024))} KiB
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {selected && <Player key={selected} name={selected} />}
        </div>
      )}
    </>
  );
}
