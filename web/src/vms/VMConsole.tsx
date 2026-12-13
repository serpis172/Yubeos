import { useEffect, useRef, useState } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { useT } from "../i18n";
import { useFocusTrap } from "../lib/useFocusTrap";
import styles from "./VMConsole.module.css";

/**
 * Serial console of one VM over /ws/vms/{name}/console (`virsh console` on the host). Binary frames are raw
 * bytes; text frames carry {"t":"resize"} / {"t":"exit"}. The guest must expose a serial console on ttyS0.
 */
export default function VMConsole({ vm, id, onClose }: { vm: string; id: string; onClose: () => void }) {
  const t = useT();
  const mount = useRef<HTMLDivElement>(null);
  const [status, setStatus] = useState(t("vms.consoleConnecting"));

  useEffect(() => {
    const el = mount.current;
    if (!el) return;
    const term = new Terminal({ convertEol: true, fontSize: 13, cursorBlink: true, scrollback: 2000 });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    fit.fit();

    const scheme = window.location.protocol === "https:" ? "wss" : "ws";
    const ws = new WebSocket(`${scheme}://${window.location.host}/ws/vms/console/${encodeURIComponent(id)}`);
    ws.binaryType = "arraybuffer";

    const sendSize = () => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ t: "resize", cols: term.cols, rows: term.rows }));
      }
    };

    ws.onopen = () => { setStatus(t("vms.consoleConnected")); sendSize(); term.focus(); };
    ws.onclose = () => setStatus(t("vms.consoleClosed"));
    ws.onerror = () => setStatus(t("vms.consoleClosed"));
    ws.onmessage = (ev) => {
      if (typeof ev.data === "string") {
        try {
          const msg = JSON.parse(ev.data) as { t?: string };
          if (msg.t === "exit") setStatus(t("vms.consoleEnded"));
        } catch { /* ignore unknown control frames */ }
        return;
      }
      term.write(new Uint8Array(ev.data as ArrayBuffer));
    };

    const data = term.onData((chunk) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(new TextEncoder().encode(chunk));
    });
    const resized = term.onResize(() => sendSize());
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);

    return () => {
      window.removeEventListener("keydown", onKey);
      resized.dispose();
      data.dispose();
      ws.close();
      term.dispose();
    };
  }, [id, onClose, t]);

  const trap = useFocusTrap<HTMLDivElement>(true);

  return (
    <div className={styles.overlay}>
      <div ref={trap} tabIndex={-1} className={styles.panel} role="dialog" aria-modal="true" aria-label={t("vms.consoleTitle", { name: vm })}>
        <header className={styles.header}>
          <strong>{t("vms.consoleTitle", { name: vm })}</strong>
          <span className={styles.status}>{status}</span>
          <button type="button" className={styles.close} onClick={onClose}>{t("vms.close")}</button>
        </header>
        <div ref={mount} className={styles.term} />
        <p className={styles.hint}>{t("vms.consoleHint")}</p>
      </div>
    </div>
  );
}
