import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAddons } from "../addons/useAddons";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useT, type Key } from "../i18n";
import { Icon } from "../shell/Icon";
import { ApiError, addonAction, getAddonCatalog, removeAddon } from "../lib/api";
import styles from "./Page.module.css";

/** Lists installed add-ons. "Open" is a plain link to a different origin in a new tab (ADR-0018): no add-on HTML is ever served from Yubeos' origin. */
export function AddonsPage() {
  return (
    <StepUpProvider>
      <AddonsPageInner />
    </StepUpProvider>
  );
}

const cancelled = (e: unknown): boolean => e instanceof Error && e.message === "cancelled";

function AddonsPageInner() {
  const t = useT();
  const stepUp = useStepUp(); // add-on actions need a recent second factor (server: step-up-required)
  const q = useAddons();
  const qc = useQueryClient();
  const catalog = useQuery({ queryKey: ["addon-catalog"], queryFn: ({ signal }) => getAddonCatalog(signal) });
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [deleteData, setDeleteData] = useState<Record<string, boolean>>({});
  useEffect(() => { document.title = `${t("addons.title")} · Yubeos`; }, [t]);

  const items = q.data?.items ?? [];
  const run = async (id: string, fn: () => Promise<unknown>) => {
    setBusy(id); setError("");
    try { await fn(); await qc.invalidateQueries(); } catch (e) { if (!cancelled(e)) setError(e instanceof ApiError ? e.message : t("addons.actionFailed")); }
    finally { setBusy(""); }
  };
  const act = (id: string, action: string) => void run(id, () => stepUp(() => addonAction(id, action)));
  // A 422 "permissions" answer means the manifest declares capabilities: confirm, then retry with consent.
  const install = async (id: string) => {
    setBusy(id); setError("");
    try { await stepUp(() => addonAction(id, "install")); }
    catch (e) {
      if (e instanceof ApiError && e.status === 422 && window.confirm(t("addons.permissions", { list: e.message }))) {
        try { await stepUp(() => addonAction(id, "install", {}, true)); } catch (e2) { if (!cancelled(e2)) setError(e2 instanceof ApiError ? e2.message : t("addons.actionFailed")); }
      } else if (!cancelled(e)) {
        setError(e instanceof ApiError ? e.message : t("addons.actionFailed"));
      }
    } finally { setBusy(""); await qc.invalidateQueries(); }
  };

  return (
    <section className={styles.page}>
      <h1>{t("addons.title")}</h1>
      <p className={styles.hint}>{t("addons.intro")}</p>
      {error && <p className={styles.error} role="alert">{error}</p>}

      {q.isPending && <div className={styles.card} aria-busy="true">{t("addons.loading")}</div>}
      {q.isError && <p className={styles.error} role="alert">{t("addons.loadFailed")}</p>}
      {q.data?.unavailable && <p className={styles.error} role="status">{t("addons.dockerDown")}</p>}

      {q.data && items.length === 0 && (
        <div className={styles.card}><p className={styles.muted}>{t("addons.empty")}</p></div>
      )}

      <ul className={styles.list}>
        {items.map((a) => (
          <li key={a.id} className={styles.item}>
            <Icon name="puzzle" />
            <div className={styles.grow}>
              <strong>{a.name}</strong>
              <span className={styles.muted}>{a.version ? `v${a.version} · ` : ""}{a.description ?? ""}</span>
            </div>
            <span className={`${styles.pill} ${a.state === "running" ? styles.ok : styles.warn}`}>
              {t(`addons.state.${a.state}` as Key)}
            </span>
            {a.url ? (
              <a className={styles.button} href={a.url} target="_blank" rel="noopener noreferrer">{t("addons.open")}</a>
            ) : a.embed !== "none" ? (
              <span className={styles.muted} title={t("addons.blockedHint")}>{t("addons.blocked")}</span>
            ) : null}
            {a.state === "running"
              ? <button className={styles.secondary} disabled={busy === a.id} onClick={() => act(a.id, "stop")}>{t("addons.stop")}</button>
              : <button className={styles.secondary} disabled={busy === a.id} onClick={() => act(a.id, "start")}>{t("addons.start")}</button>}
            <label className={styles.muted}>
              <input type="checkbox" checked={!!deleteData[a.id]} onChange={(e) => setDeleteData((d) => ({ ...d, [a.id]: e.target.checked }))} />
              {t("addons.deleteData")}
            </label>
            <button
              className={styles.danger}
              disabled={busy === a.id}
              onClick={() => {
                if (window.confirm(t("addons.removeConfirm", { name: a.name }))) {
                  void run(a.id, () => stepUp(() => removeAddon(a.id, !!deleteData[a.id])));
                }
              }}
            >
              {t("addons.remove")}
            </button>
          </li>
        ))}
      </ul>

      <h2>{t("addons.catalog")}</h2>
      <p className={styles.hint}>{t("addons.catalogHint")}</p>
      {catalog.isError && <p className={styles.error} role="alert">{t("addons.actionFailed")}</p>}
      {catalog.data?.items.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("addons.emptyCatalog")}</p></div>}
      <ul className={styles.list}>
        {(catalog.data?.items ?? []).filter((c) => !c.installed).map((c) => (
          <li key={c.id} className={styles.item}>
            <Icon name="puzzle" />
            <div className={styles.grow}>
              <strong>{c.name}</strong>
              <span className={styles.muted}>{c.version ? `v${c.version} · ` : ""}{c.description ?? ""}</span>
              <span className={styles.muted}>{c.categories?.join(" · ")}</span>
            </div>
            <button className={styles.button} disabled={busy === c.id} onClick={() => void install(c.id)}>
              {busy === c.id ? t("addons.installing") : t("addons.install")}
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}
