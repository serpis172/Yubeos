import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAddons } from "../addons/useAddons";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { getLang, useT, type Key } from "../i18n";
import { Icon } from "../shell/Icon";
import { ApiError, addonAction, getAddonCatalog, getAddonLogs, getAddonStore, importAddon, removeAddon, type AddonStoreApp } from "../lib/client";
import { Skeleton } from "../components/Skeleton";
import { Dialog } from "../components/Dialog";
import { LoadError } from "../components/LoadError";
import { DataTable } from "../components/DataTable";
import { Badge, Field } from "../components";
import styles from "./Page.module.css";

/** Lists installed add-ons, browses the CasaOS app store and shows container logs.
 *  "Open" is a plain link to a different origin in a new tab (ADR-0018): no add-on HTML is ever served from Yubeos' origin. */
export function AddonsPage() {
  return (
    <StepUpProvider>
      <AddonsPageInner />
    </StepUpProvider>
  );
}

const cancelled = (e: unknown): boolean => e instanceof Error && e.message === "cancelled";

/** Cards per store page: the catalogue has ~180 apps and the page reads one screen at a time (A-E04). */
const STORE_PAGE = 24;

/** Loads an app-store icon only when its card is about to enter the viewport (docs/ROADMAP.md A-E04). */
function StoreIcon({ src }: { src?: string }) {
  const ref = useRef<HTMLSpanElement | null>(null);
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === "undefined");
  useEffect(() => {
    if (!src || visible) return;
    const el = ref.current;
    if (!el) return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) {
        setVisible(true);
        io.disconnect();
      }
    }, { rootMargin: "200px" });
    io.observe(el);
    return () => io.disconnect();
  }, [src, visible]);
  return (
    <span ref={ref} className={styles.storeIcon} aria-hidden="true">
      {visible && src ? <img src={src} alt="" width={40} height={40} loading="lazy" /> : <Icon name="puzzle" />}
    </span>
  );
}

/** pick resolves a store string in the interface language (CasaOS ships both, English is the fallback). */
function pick(localized?: { en?: string; it?: string }): string {
  if (!localized) return "";
  return (getLang() === "it" ? localized.it || localized.en : localized.en || localized.it) || "";
}

function AddonsPageInner() {
  const t = useT();
  const stepUp = useStepUp(); // add-on actions need a recent second factor (server: step-up-required)
  const q = useAddons();
  const qc = useQueryClient();
  const catalog = useQuery({ queryKey: ["addon-catalog"], queryFn: ({ signal }) => getAddonCatalog(signal) });
  const store = useQuery({ queryKey: ["addon-store"], queryFn: ({ signal }) => getAddonStore(signal), staleTime: 5 * 60_000, retry: false });
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [deleteData, setDeleteData] = useState<Record<string, boolean>>({});
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState("");
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState<AddonStoreApp | null>(null);
  const [logsFor, setLogsFor] = useState<{ id: string; name: string } | null>(null);
  const [compose, setCompose] = useState({ open: false, name: "", id: "", body: "", accept: false, error: "", busy: false });
  // The shared Dialog component now owns the focus trap and Escape handling for each modal.
  const logs = useQuery({
    queryKey: ["addon-logs", logsFor?.id ?? ""],
    queryFn: ({ signal }) => getAddonLogs(logsFor?.id ?? "", 200, signal),
    enabled: !!logsFor,
    retry: false,
  });
  useEffect(() => { document.title = `${t("addons.title")} · Yubeos`; }, [t]);



  const items = q.data?.items ?? [];
  const run = async (id: string, fn: () => Promise<unknown>) => {
    setBusy(id); setError("");
    try { await fn(); await qc.invalidateQueries(); } catch (e) { if (!cancelled(e)) setError(e instanceof ApiError ? e.message : t("addons.actionFailed")); }
    finally { setBusy(""); }
  };
  const act = (id: string, action: string) => void run(id, () => stepUp(() => addonAction(id, action)));
  // A 422 "permissions" answer means the manifest declares capabilities: confirm, then retry with consent.
  const install = async (id: string): Promise<boolean> => {
    setBusy(id); setError("");
    try { await stepUp(() => addonAction(id, "install")); }
    catch (e) {
      if (e instanceof ApiError && e.status === 422 && window.confirm(t("addons.permissions", { list: e.message }))) {
        try { await stepUp(() => addonAction(id, "install", {}, true)); } catch (e2) {
          if (!cancelled(e2)) setError(e2 instanceof ApiError ? e2.message : t("addons.actionFailed"));
          setBusy(""); return false;
        }
      } else if (!cancelled(e)) {
        setError(e instanceof ApiError ? e.message : t("addons.actionFailed"));
        setBusy(""); return false;
      }
    }
    setBusy(""); await qc.invalidateQueries(); return true;
  };

  const storeItems = useMemo(() => store.data?.items ?? [], [store.data]);
  const categories = useMemo(
    () => Array.from(new Set(storeItems.map((a) => a.category ?? "").filter(Boolean))).sort((a, b) => a.localeCompare(b)),
    [storeItems],
  );
  // The installed list gets its update badge from the store entry, not from the add-on itself.
  const storeByID = useMemo(() => new Map(storeItems.map((s) => [s.id, s])), [storeItems]);
  const filtered = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return storeItems.filter((a) => {
      if (category && a.category !== category) return false;
      if (!needle) return true;
      return [a.name, a.id, a.category ?? "", pick(a.tagline), a.author ?? ""].join(" ").toLowerCase().includes(needle);
    });
  }, [storeItems, category, search]);
  const pageCount = Math.max(1, Math.ceil(filtered.length / STORE_PAGE));
  const current = Math.min(page, pageCount - 1);
  const pageItems = useMemo(
    () => filtered.slice(current * STORE_PAGE, (current + 1) * STORE_PAGE),
    [filtered, current],
  );

  // A pasted compose file is installed through the same audit as a store app: a 422 that names permissions is
  // confirmed with the consent checkbox instead of a popup, so the admin can see what is being granted.
  const submitCompose = async () => {
    setCompose((c) => ({ ...c, busy: true, error: "" }));
    try {
      await stepUp(() => importAddon({ id: compose.id, name: compose.name, compose: compose.body, acceptPermissions: compose.accept }));
      setCompose({ open: false, name: "", id: "", body: "", accept: false, error: "", busy: false });
      await qc.invalidateQueries();
    } catch (e) {
      setCompose((c) => ({ ...c, busy: false, error: e instanceof ApiError ? e.message : t("addons.importFailed") }));
      // A start that failed still leaves the package on disk, so the add-on is now listed as failed: refresh the list
      // behind the dialog instead of hiding what happened.
      await qc.invalidateQueries();
    }
  };

  return (
    <section className={styles.page}>
      <header className={styles.pageHead}>
        <div>
          <h1>{t("addons.title")}</h1>
          <p className={styles.hint}>{t("addons.intro")}</p>
        </div>
        <span className={styles.spacer} />
        <button className={styles.secondary} onClick={() => setCompose((c) => ({ ...c, open: true }))}>{t("addons.import")}</button>
      </header>
      {error && <p className={styles.error} role="alert">{error}</p>}

      {q.isPending && <div className={styles.card} aria-busy="true"><Skeleton lines={4} label={t("addons.loading")} tall /></div>}
      {q.isError && <LoadError message={t("addons.loadFailed")} onRetry={() => void q.refetch()} />}
      {q.data?.unavailable && <p className={styles.error} role="status">{t("addons.dockerDown")}</p>}

      {q.data && items.length === 0 && (
        <div className={styles.card}><p className={styles.muted}>{t("addons.empty")}</p></div>
      )}

      <ul className={styles.list}>
        {items.map((a) => (
          <li key={a.id} className={styles.item}>
            {a.icon ? <img className={styles.storeIcon} src={a.icon} alt="" width={32} height={32} /> : <Icon name="puzzle" />}
            <div className={styles.grow}>
              <strong>{a.name}</strong>
              <span className={styles.muted}>{a.version ? `v${a.version} · ` : ""}{a.description ?? ""}</span>
            </div>
            <Badge tone={a.state === "running" ? "ok" : "warn"}>
              {t(`addons.state.${a.state}` as Key)}
            </Badge>
            {storeByID.get(a.id)?.updateAvailable && (
              <Badge tone="info">{t("addons.updateAvailable")}</Badge>
            )}
            {a.url ? (
              <a className={styles.button} href={a.url} target="_blank" rel="noopener noreferrer">{t("addons.open")}</a>
            ) : a.embed !== "none" ? (
              <span className={styles.muted} title={t("addons.blockedHint")}>{t("addons.blocked")}</span>
            ) : null}
            {a.state === "running"
              ? <button className={styles.secondary} disabled={busy === a.id} onClick={() => act(a.id, "stop")}>{t("addons.stop")}</button>
              : <button className={styles.secondary} disabled={busy === a.id} onClick={() => act(a.id, "start")}>{t("addons.start")}</button>}
            {storeByID.get(a.id)?.updateAvailable && (
              <button className={styles.secondary} disabled={busy === a.id} onClick={() => act(a.id, "update")}>
                {t("addons.update")}
              </button>
            )}
            			<button
			  className={styles.secondary}
			  disabled={busy === a.id}
			  title={t("addons.rollbackHint")}
			  onClick={() => {
				if (window.confirm(t("addons.rollbackConfirm", { name: a.name }))) act(a.id, "rollback");
			  }}
			>
			  {t("addons.rollback")}
			</button>
			<button className={styles.secondary} onClick={() => setLogsFor({ id: a.id, name: a.name })}>{t("addons.logs")}</button>
            <label className={`${styles.muted} ${styles.check}`}>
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

      <h2>{t("addons.store")}</h2>
      <p className={styles.hint}>{t("addons.storeHint")}</p>
      {store.isPending && <div className={styles.card} aria-busy="true">{t("addons.storeLoading")}</div>}
      {store.isError && <p className={styles.muted}>{t("addons.storeFailed")}</p>}
      {store.data && (
        <>
          <div className={styles.storeBar}>
            <input
              className={styles.storeSearch}
              type="search"
              value={search}
              placeholder={t("addons.storeSearch")}
              aria-label={t("addons.storeSearch")}
              onChange={(e) => { setSearch(e.target.value); setPage(0); }}
            />
          </div>
          {categories.length > 0 && (
            <div className={styles.chips}>
              <button className={`${styles.chip} ${category === "" ? styles.chipActive : ""}`} onClick={() => { setCategory(""); setPage(0); }}>
                {t("addons.storeAll")}
              </button>
              {categories.map((c) => (
                <button key={c} className={`${styles.chip} ${category === c ? styles.chipActive : ""}`} onClick={() => { setCategory(c); setPage(0); }}>
                  {c}
                </button>
              ))}
            </div>
          )}
          {filtered.length === 0 ? (
            <div className={styles.card}><p className={styles.muted}>{t("addons.storeEmpty")}</p></div>
          ) : (
            <>
              <div className={styles.storeGrid}>
                {pageItems.map((a) => (
                  <button key={a.id} className={styles.storeCard} onClick={() => setSelected(a)}>
                    <span className={styles.storeHead}>
                      <StoreIcon src={a.icon} />
                      <span className={styles.storeTitle}>
                        <strong>{a.name}</strong>
                        <span className={styles.muted}>{a.category ?? ""}{a.version ? `${a.category ? " · " : ""}v${a.version}` : ""}</span>
                      </span>
                    </span>
                    <p className={styles.tagline}>{pick(a.tagline)}</p>
                    <span className={styles.chips}>
                      {a.installed && <Badge tone="ok">{t("addons.storeInstalled")}</Badge>}
                      {a.updateAvailable && <Badge tone="info">{t("addons.updateAvailable")}</Badge>}
                      {a.permissions?.map((p) => <Badge key={p} tone="warn">{p}</Badge>)}
                    </span>
                  </button>
                ))}
              </div>
              {pageCount > 1 && (
                <div className={styles.row}>
                  <button type="button" className={styles.secondary} disabled={current === 0} onClick={() => setPage(current - 1)}>
                    {t("addons.storePrev")}
                  </button>
                  <span className={styles.muted} role="status">
                    {t("addons.storePage", { page: String(current + 1), pages: String(pageCount) })}
                  </span>
                  <button type="button" className={styles.secondary} disabled={current >= pageCount - 1} onClick={() => setPage(current + 1)}>
                    {t("addons.storeNext")}
                  </button>
                </div>
              )}
            </>
          )}
          {(store.data.errors?.length ?? 0) > 0 && (
            <p className={styles.notice}>
              {t("addons.storeRefused", { count: store.data.errors?.length ?? 0 })} — {t("addons.storeRefusedHint")}
            </p>
          )}
        </>
      )}

      <h2>{t("addons.catalog")}</h2>
      <p className={styles.hint}>{t("addons.catalogHint")}</p>
      {catalog.isError && <p className={styles.muted}>{t("addons.actionFailed")}</p>}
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

      {selected && (
        <Dialog open onClose={() => setSelected(null)} ariaLabel={selected.name}>
            <div className={styles.storeHead}>
              {selected.icon ? <img className={styles.storeIcon} src={selected.icon} alt="" width={48} height={48} /> : <Icon name="puzzle" />}
              <div className={styles.storeTitle}>
                <strong>{selected.name}</strong>
                <span className={styles.muted}>
                  {[selected.category, selected.version ? `v${selected.version}` : "", selected.author].filter(Boolean).join(" · ")}
                </span>
              </div>
            </div>
            {pick(selected.description) && <p className={styles.description}>{pick(selected.description)}</p>}

            {selected.ports && selected.ports.length > 0 && (
              <div>
                <h3>{t("addons.storePorts")}</h3>
                <DataTable
                  columns={[
                    { key: "host", header: "Host", render: (p) => (p.host ? p.host : "auto") },
                    { key: "container", header: "Container", render: (p) => p.container },
                    { key: "proto", header: "Proto", render: (p) => p.protocol ?? "tcp" },
                  ]}
                  rows={selected.ports}
                  rowKey={(p) => `${p.container}-${p.protocol ?? "tcp"}`}
                />
              </div>
            )}

            {selected.volumes && selected.volumes.length > 0 && (
              <div>
                <h3>{t("addons.storeVolumes")}</h3>
                <ul className={styles.list}>
                  {selected.volumes.map((v) => <li key={v} className={styles.muted}>{v}</li>)}
                </ul>
              </div>
            )}

            <div>
              <h3>{t("addons.storePermissions")}</h3>
              <div className={styles.chips}>
                {(selected.permissions?.length ?? 0) === 0
                  ? <span className={styles.muted}>{t("addons.storeNone")}</span>
                  : selected.permissions?.map((p) => <Badge key={p} tone="warn">{p}</Badge>)}
              </div>
            </div>

            {selected.screenshots && selected.screenshots.length > 0 && (
              <div>
                <h3>{t("addons.storeScreenshots")}</h3>
                <div className={styles.shots}>
                  {selected.screenshots.map((u) => (
                    <a key={u} href={u} target="_blank" rel="noopener noreferrer">{u.split("/").pop()}</a>
                  ))}
                </div>
              </div>
            )}

            <div className={styles.row}>
              {selected.installed ? (
                <>
                  <Badge tone="ok">{t("addons.storeInstalled")}</Badge>
                  {selected.updateAvailable && (
                    <button className={styles.button} disabled={busy === selected.id} onClick={() => act(selected.id, "update")}>
                      {t("addons.update")}
                    </button>
                  )}
                </>
              ) : (
                <button
                  className={styles.button}
                  disabled={busy === selected.id}
                  onClick={() => { void install(selected.id).then((ok) => { if (ok) setSelected(null); }); }}
                >
                  {busy === selected.id ? t("addons.installing") : t("addons.install")}
                </button>
              )}
              {selected.website && (
                <a className={styles.secondary} href={selected.website} target="_blank" rel="noopener noreferrer">{t("addons.storeWebsite")}</a>
              )}
              <button className={styles.secondary} onClick={() => setSelected(null)}>{t("addons.storeClose")}</button>
            </div>
        </Dialog>
      )}

      {compose.open && (
        <Dialog open onClose={() => setCompose((c) => ({ ...c, open: false }))} ariaLabel={t("addons.importTitle")}>
            <div className={styles.storeTitle}>
              <strong>{t("addons.importTitle")}</strong>
              <span className={styles.muted}>{t("addons.importHint")}</span>
            </div>
            <div className={styles.row}>
              <Field label={t("addons.importName")} htmlFor="addon-import-name">
                <input id="addon-import-name" value={compose.name} onChange={(e) => setCompose((c) => ({ ...c, name: e.target.value }))} />
              </Field>
              <Field label={t("addons.importId")} htmlFor="addon-import-id">
                <input id="addon-import-id" value={compose.id} onChange={(e) => setCompose((c) => ({ ...c, id: e.target.value }))} />
              </Field>
            </div>
            <Field label={t("addons.importCompose")} htmlFor="addon-import-compose" style={{ maxWidth: "none" }}>
              <textarea
                id="addon-import-compose"
                rows={12}
                spellCheck={false}
                value={compose.body}
                placeholder={"services:\n  web:\n    image: nginx:1.27\n    ports:\n      - target: 80\n        published: \"8080\"\n"}
                onChange={(e) => setCompose((c) => ({ ...c, body: e.target.value }))}
                style={{ fontFamily: "var(--y-font-mono)", fontSize: 12.5 }}
              />
            </Field>
            <label className={styles.muted}>
              <input type="checkbox" checked={compose.accept} onChange={(e) => setCompose((c) => ({ ...c, accept: e.target.checked }))} />
              {" "}{t("addons.importAccept")}
            </label>
            {compose.error && <p className={styles.error} role="alert">{compose.error}</p>}
            <div className={styles.row}>
              <button className={styles.button} disabled={compose.busy || !compose.body.trim()} onClick={() => void submitCompose()}>
                {compose.busy ? t("addons.installing") : t("addons.importSubmit")}
              </button>
              <button className={styles.secondary} onClick={() => setCompose((c) => ({ ...c, open: false }))}>{t("addons.importCancel")}</button>
            </div>
        </Dialog>
      )}

      {logsFor && (
        <Dialog open onClose={() => setLogsFor(null)} ariaLabel={t("addons.logsTitle", { name: logsFor.name })}>
            <div className={styles.storeHead}>
              <div className={styles.storeTitle}>
                <strong>{t("addons.logsTitle", { name: logsFor.name })}</strong>
                <span className={styles.muted}>{logsFor.id}</span>
              </div>
            </div>
            {logs.isPending && <p className={styles.muted}>{t("addons.storeLoading")}</p>}
            {logs.isError && <p className={styles.error} role="alert">{t("addons.logsFailed")}</p>}
            {logs.data && (
              logs.data.lines.length === 0
                ? <p className={styles.muted}>{t("addons.logsEmpty")}</p>
                : <pre className={styles.logs}>{logs.data.lines.join("\n")}</pre>
            )}
            <div className={styles.row}>
              <button className={styles.secondary} onClick={() => void logs.refetch()}>{t("addons.logsRefresh")}</button>
              <button className={styles.secondary} onClick={() => setLogsFor(null)}>{t("addons.logsClose")}</button>
            </div>
        </Dialog>
      )}
    </section>
  );
}
