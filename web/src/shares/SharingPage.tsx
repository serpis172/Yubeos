import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { StepUpProvider } from "../auth/StepUp";
import { useT } from "../i18n";
import { ApiError, applyShares, createShare, deleteShare, getFileRoots, listShares, type Share } from "../lib/api";
import { parseClients } from "./clients";
import { SmbPasswordCard } from "./SmbPasswordCard";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

/** Sharing (docs/modules/storage.md §5, Phase 6): SMB/NFS shares, rendered configuration and drift. */
export function SharingPage() {
  return (
    <StepUpProvider>
      <SharingPageInner />
    </StepUpProvider>
  );
}

function SharingPageInner() {
  const t = useT();
  const qc = useQueryClient();
  const shares = useQuery({ queryKey: ["shares"], queryFn: ({ signal }) => listShares(signal) });
  const roots = useQuery({ queryKey: ["file-roots"], queryFn: ({ signal }) => getFileRoots(signal) });
  const [name, setName] = useState("");
  const [pathChoice, setPath] = useState("");
  const [protocol, setProtocol] = useState<"smb" | "nfs">("smb");
  const [readOnly, setReadOnly] = useState(true);
  const [clients, setClients] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => { document.title = `${t("sharing.title")} · Yubeos`; }, [t]);
  // The first root is the default, derived on render; a choice from the select wins.
  const path = pathChoice || roots.data?.roots[0]?.path || "";

  const refresh = () => void qc.invalidateQueries({ queryKey: ["shares"] });
  const create = async () => {
    setBusy(true); setError("");
    try {
      const s: Share = { name, path, protocol, readOnly, browseable: true, guestOk: false, timeMachine: false,
        recycleBin: protocol === "smb", validUsers: [], validGroups: [], hostsAllow: parseClients(clients), enabled: true };
      await createShare(s);
      setName("");
      setClients("");
      refresh();
    } catch (e) { setError(e instanceof ApiError ? e.message : t("sharing.loadFailed")); }
    finally { setBusy(false); }
  };
  const remove = async (s: Share) => {
    if (!window.confirm(t("sharing.deleteConfirm", { name: s.name }))) return;
    setError("");
    try { await deleteShare(s.id ?? ""); refresh(); } catch (e) { setError(e instanceof ApiError ? e.message : t("sharing.loadFailed")); }
  };
  const apply = async () => {
    setBusy(true); setError(""); setNotice("");
    try { await applyShares(); setNotice(t("sharing.applied")); refresh(); } catch (e) { setError(e instanceof ApiError ? e.message : t("sharing.loadFailed")); }
    finally { setBusy(false); }
  };

  const driftLabel = (state: string): string => {
    switch (state) {
      case "in-sync": return t("sharing.inSync");
      case "drift": return t("sharing.drift");
      case "not-applied": return t("sharing.notApplied");
      default: return state;
    }
  };

  return (
    <section className={styles.page}>
      <h1>{t("sharing.title")}</h1>
      <p className={styles.hint}>{t("sharing.intro")}</p>

      <SmbPasswordCard />

      {shares.data && (
        <div className={styles.row}>
          {(shares.data.drift ?? []).map((d) => (
            <span key={d.protocol} className={`${styles.pill} ${d.state === "in-sync" ? styles.ok : styles.warn}`}>
              {(d.protocol ?? "").toUpperCase()}: {driftLabel(d.state ?? "")}
            </span>
          ))}
        </div>
      )}

      {error && <p className={styles.error} role="alert">{error}</p>}
      {notice && <p className={styles.notice} role="status">{notice}</p>}
      {shares.isError && <LoadError message={t("sharing.loadFailed")} onRetry={() => void shares.refetch()} />}
      {shares.isPending && <div className={styles.card} aria-busy="true"><SkeletonTable rows={4} cols={4} label={t("sharing.loading")} /></div>}
      {shares.data?.items.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("sharing.empty")}</p></div>}

      <ul className={styles.list}>
        {(shares.data?.items ?? []).map((s) => (
          <li key={s.id} className={styles.item}>
            <div className={styles.grow}>
              <strong>{s.name}</strong>
              <span className={styles.muted}>
                {s.protocol.toUpperCase()} · {s.path}{s.readOnly ? " · " + t("sharing.readOnly") : ""}
                {(s.hostsAllow ?? []).length > 0 ? ` · ${(s.hostsAllow ?? []).join(", ")}` : ""}
              </span>
              {s.protocol === "nfs" && (s.hostsAllow ?? []).length === 0 && <span className={styles.error}>{t("sharing.noClients")}</span>}
            </div>
            <button className={styles.link} aria-label={`${t("sharing.delete")}: ${s.name}`} onClick={() => void remove(s)}>
              {t("sharing.delete")}
            </button>
          </li>
        ))}
      </ul>

      <div className={styles.card}>
        <h2>{t("sharing.create")}</h2>
        <div className={styles.row} style={{ alignItems: "flex-start" }}>
          <div className={styles.field}>
            <label htmlFor="share-name">{t("sharing.name")}</label>
            <input id="share-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={32} />
          </div>
          <div className={styles.field} style={{ maxWidth: 140 }}>
            <label htmlFor="share-protocol">{t("sharing.protocol")}</label>
            <select id="share-protocol" value={protocol} onChange={(e) => setProtocol(e.target.value as "smb" | "nfs")}>
              <option value="smb">SMB</option>
              <option value="nfs">NFS</option>
            </select>
          </div>
        </div>
        <div className={styles.field}>
          <label htmlFor="share-path">{t("sharing.path")}</label>
          <input id="share-path" value={path} onChange={(e) => setPath(e.target.value)} />
        </div>
        <div className={styles.field}>
          <label htmlFor="share-clients">{protocol === "nfs" ? t("sharing.clientsRequired") : t("sharing.clientsOptional")}</label>
          <input id="share-clients" value={clients} onChange={(e) => setClients(e.target.value)} placeholder="192.168.1.0/24, 10.0.0.5" spellCheck={false} aria-required={protocol === "nfs"} />
        </div>
        {protocol === "nfs" && <p className={styles.muted}>{t("sharing.clientsHintNfs")}</p>}
        <label className={styles.check}><input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} /> {t("sharing.readOnly")}</label>
        <div className={styles.row}>
          <button className={styles.button} disabled={busy || !name || !path || (protocol === "nfs" && parseClients(clients).length === 0)} onClick={() => void create()}>{t("sharing.create")}</button>
          <button className={styles.secondary} disabled={busy} onClick={() => void apply()}>{t("sharing.apply")}</button>
        </div>
      </div>
    </section>
  );
}
