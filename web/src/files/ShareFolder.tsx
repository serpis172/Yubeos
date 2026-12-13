import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, applyShares, createShare, type Share } from "../lib/api";
import { useFocusTrap } from "../lib/useFocusTrap";
import { parseClients } from "../shares/clients";
import styles from "../pages/Page.module.css";

interface Props {
  /** Absolute path of the folder on the host (this is what Samba and NFS export). */
  path: string;
  /** Folder name, used as the suggested share name. */
  name: string;
  onClose: () => void;
}

const shareName = (folder: string): string =>
  folder.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^[^A-Za-z0-9]+/, "").slice(0, 32) || "share";

/**
 * Shares one folder without leaving the File Explorer (docs/ROADMAP.md follow-up 7). It writes the same share row
 * Settings → Sharing writes, then applies the rendered configuration, so the export is live and not just stored.
 * SMB and NFS rules are the server's: a name must be a bare identifier and an NFS share must name its clients.
 */
export function ShareFolder({ path, name, onClose }: Props) {
  const t = useT();
  const qc = useQueryClient();
  const [protocol, setProtocol] = useState<"smb" | "nfs">("smb");
  const [share, setShare] = useState(shareName(name));
  const [readOnly, setReadOnly] = useState(true);
  const [clients, setClients] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onClose]);

  const submit = async () => {
    setBusy(true); setError(""); setDone("");
    try {
      const body: Share = {
        name: share, path, protocol, readOnly, browseable: true, guestOk: false,
        timeMachine: false, recycleBin: protocol === "smb", validUsers: [], validGroups: [],
        hostsAllow: protocol === "nfs" ? parseClients(clients) : [], enabled: true,
      };
      await createShare(body);
      await qc.invalidateQueries({ queryKey: ["shares"] });
      // Apply at once: a stored share that was never applied is a config the admin cannot use yet.
      try {
        await applyShares();
        setDone(t("files.shareDone", { name: share }));
      } catch {
        setDone(t("files.shareStored", { name: share }));
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("files.shareFailed"));
    } finally {
      setBusy(false);
    }
  };

  const trap = useFocusTrap<HTMLDivElement>(true);

  return (
    <div className={styles.modalBackdrop} role="presentation">
      <div ref={trap} tabIndex={-1} className={styles.modal} role="dialog" aria-modal="true" aria-label={t("files.shareTitle")}>
        <div className={styles.storeTitle}>
          <strong>{t("files.shareTitle")}</strong>
          <span className={styles.muted}>{path}</span>
        </div>
        <p className={styles.hint}>{t("files.shareHint")}</p>

        <div className={styles.row}>
          <label className={styles.field}>
            <span>{t("files.shareName")}</span>
            <input value={share} onChange={(e) => setShare(e.target.value)} />
          </label>
          <label className={styles.field}>
            <span>{t("files.shareProtocol")}</span>
            <select value={protocol} onChange={(e) => setProtocol(e.target.value as "smb" | "nfs")}>
              <option value="smb">SMB</option>
              <option value="nfs">NFS</option>
            </select>
          </label>
        </div>

        {protocol === "nfs" && (
          <label className={styles.field} style={{ maxWidth: "none" }}>
            <span>{t("files.shareClients")}</span>
            <input value={clients} onChange={(e) => setClients(e.target.value)} placeholder="192.168.1.0/24" />
          </label>
        )}

        <label className={styles.muted}>
          <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} /> {t("files.shareReadOnly")}
        </label>

        {error && <p className={styles.error} role="alert">{error}</p>}
        {done && <p className={styles.notice} role="status">{done}</p>}

        <div className={styles.row}>
          <button className={styles.button} disabled={busy || !!done} onClick={() => void submit()}>
            {busy ? t("files.shareWorking") : t("files.shareCreate")}
          </button>
          <button className={styles.secondary} onClick={onClose}>{t("files.shareClose")}</button>
        </div>
      </div>
    </div>
  );
}
