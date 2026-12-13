import { useEffect, useMemo, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, deleteEntry, downloadArchive, extractArchive, fileDownloadUrl, getFileRoots, listFiles,
  makeDirectory, renameEntry, uploadFile } from "../lib/api";
import { useMe } from "../auth/useMe";
import { FileViewer } from "./FileViewer";
import { ShareFolder } from "./ShareFolder";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

const fmtBytes = (n: number): string => {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
};

const fmtDate = (iso: string): string => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : d.toLocaleString();
};

/** A compact type marker: the table stays readable without loading a hundred icons. */
function fileGlyph(name: string, dir: boolean, link: boolean): string {
  if (link) return "🔗";
  if (dir) return "📁";
  if (/\.(png|jpe?g|gif|webp|svg|bmp|avif|ico)$/i.test(name)) return "🖼️";
  if (/\.(mp3|flac|wav|ogg|m4a)$/i.test(name)) return "🎵";
  if (/\.(mp4|webm|mkv|mov)$/i.test(name)) return "🎬";
  if (/\.pdf$/i.test(name)) return "📕";
  if (/\.(zip|gz|tar|7z|rar|xz)$/i.test(name)) return "🗜️";
  if (/\.(md|markdown|txt|log|conf|ya?ml|json|tsv?|ini|toml|env)$/i.test(name)) return "📄";
  if (/\.(js|jsx|ts|tsx|css|html|go|py|rs|c|h|cpp|java|sh|sql|php|rb|lua|kt|swift)$/i.test(name)) return "🧾";
  return "📦";
}

/** File Explorer (docs/modules/files.md): one root at a time, fold-in table, atomic uploads, streamed ZIP, and a
 *  viewer/editor for the files that make sense to open in the browser. */
const NO_PATHS: string[] = [];

export function FilesPage() {
  const t = useT();
  const qc = useQueryClient();
  const roots = useQuery({ queryKey: ["file-roots"], queryFn: ({ signal }) => getFileRoots(signal) });
  const [rootChoice, setRoot] = useState("");
  const [path, setPath] = useState(".");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<{ path: string; name: string } | null>(null);
  const [sharing, setSharing] = useState<{ abs: string; name: string } | null>(null);
  const me = useMe();
  const canShare = me.data?.role === "admin";

  const root = rootChoice || roots.data?.roots[0]?.id || "";
  // A selection and a filter belong to one folder: both are keyed by it and never carried into another folder.
  const folderKey = `${root}\u0000${path}`;
  const [selection, setSelection] = useState<{ key: string; paths: string[] }>({ key: "", paths: NO_PATHS });
  const [filterState, setFilter] = useState<{ key: string; value: string }>({ key: "", value: "" });
  const selected = selection.key === folderKey ? selection.paths : NO_PATHS;
  const filter = filterState.key === folderKey ? filterState.value : "";
  const setSelected = (next: string[] | ((cur: string[]) => string[])) =>
    setSelection((cur) => {
      const base = cur.key === folderKey ? cur.paths : NO_PATHS;
      return { key: folderKey, paths: typeof next === "function" ? next(base) : next };
    });

  useEffect(() => { document.title = `${t("files.title")} · Yubeos`; }, [t]);

  // The server pages large folders (cursor = last name of the previous page): keep fetching on demand.
  const list = useInfiniteQuery({
    queryKey: ["files", root, path],
    queryFn: ({ pageParam, signal }) => listFiles(root, path, { after: pageParam || undefined }, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: !!root,
  });
  const entries = useMemo(() => list.data?.pages.flatMap((p) => p.entries) ?? [], [list.data]);
  const visible = useMemo(() => {
    const needle = filter.trim().toLowerCase();
    return needle ? entries.filter((e) => e.name.toLowerCase().includes(needle)) : entries;
  }, [entries, filter]);
  const segments = useMemo(() => (path === "." ? [] : path.split("/")), [path]);
  // files.roots mode: ro — the server refuses the writes too, this only hides buttons that cannot work.
  const rootPath = roots.data?.roots.find((r) => r.id === root)?.path ?? "";
  const readOnly = roots.data?.roots.find((r) => r.id === root)?.readOnly === true;
  const noRoots = roots.data?.roots.length === 0;

  const refresh = () => { setSelected([]); void qc.invalidateQueries({ queryKey: ["files"] }); };
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true); setError("");
    try { await fn(); refresh(); } catch (e) { setError(e instanceof ApiError ? e.message : t("files.actionFailed")); }
    finally { setBusy(false); }
  };

  const newFolder = () => {
    const name = window.prompt(t("files.namePrompt"));
    if (name) void run(() => makeDirectory(root, path, name));
  };
  const newFile = () => {
    const name = window.prompt(t("files.newFilePrompt"));
    if (!name) return;
    void run(async () => {
      const entry = await uploadFile(root, path, name, new Blob([]), false);
      setOpen({ path: entry.path, name: entry.name });
    });
  };
  const rename = (p: string, name: string) => {
    const next = window.prompt(t("files.rename"), name);
    if (next && next !== name) void run(() => renameEntry(root, p, next));
  };
  const remove = (p: string, name: string, recursive: boolean) => {
    if (window.confirm(t("files.deleteConfirm", { name }))) void run(() => deleteEntry(root, p, recursive));
  };
  const upload = async (files: FileList) => {
    for (const f of Array.from(files)) {
      try {
        await uploadFile(root, path, f.name, f, false);
      } catch (e) {
        if (e instanceof ApiError && e.status === 409 && window.confirm(t("files.overwrite"))) {
          try { await uploadFile(root, path, f.name, f, true); } catch (e2) { setError(e2 instanceof ApiError ? e2.message : t("files.actionFailed")); }
        } else {
          setError(e instanceof ApiError ? e.message : t("files.actionFailed"));
        }
      }
    }
    refresh();
  };
  const archive = async () => {
    setBusy(true); setError("");
    try { await downloadArchive(root, selected); } catch (e) { setError(e instanceof ApiError ? e.message : t("files.actionFailed")); }
    finally { setBusy(false); }
  };
  const toggle = (p: string) => setSelected((s) => (s.includes(p) ? s.filter((x) => x !== p) : [...s, p]));
  // The ZIP is already on disk: the server checks every member name before it writes anything.
  const extract = (p: string, name: string) => {
    const suggested = path === "." ? name.replace(/\.zip$/i, "") : `${path}/${name.replace(/\.zip$/i, "")}`;
    const dest = window.prompt(t("files.extractPrompt"), suggested);
    if (!dest) return;
    void run(async () => {
      try { await extractArchive({ root, path: p, dest }); }
      catch (e) {
        if (e instanceof ApiError && e.status === 409 && window.confirm(t("files.overwrite"))) {
          await extractArchive({ root, path: p, dest, overwrite: true });
          return;
        }
        throw e;
      }
    });
  };

  return (
    <section className={styles.page}>
      <header className={styles.pageHead}>
        <div>
          <h1>{t("files.title")}</h1>
          <p className={styles.hint}>{t("files.intro")}</p>
        </div>
      </header>

      <div className={styles.toolbar}>
        <label className={styles.selectField}>
          <span>{t("files.roots")}</span>
          <select value={root} onChange={(e) => { setRoot(e.target.value); setPath("."); }} aria-label={t("files.roots")}>
            {(roots.data?.roots ?? []).map((r) => <option key={r.id} value={r.id}>{r.label}</option>)}
          </select>
        </label>
        {readOnly && <span className={styles.pill} title={t("files.readOnlyHint")}>{t("files.readOnly")}</span>}
        <span className={styles.spacer} />
        <input
          className={styles.searchField}
          type="search"
          value={filter}
          placeholder={t("files.filter")}
          aria-label={t("files.filter")}
          onChange={(e) => setFilter({ key: folderKey, value: e.target.value })}
        />
      </div>

      <nav aria-label={t("files.breadcrumb")} className={styles.breadcrumb}>
        <button className={styles.crumb} onClick={() => setPath(".")}>{root ? roots.data?.roots.find((r) => r.id === root)?.label ?? "/" : "/"}</button>
        {segments.map((s, i) => (
          <span key={s + i} className={styles.crumbSep}>
            <span aria-hidden="true">/</span>
            <button className={styles.crumb} onClick={() => setPath(segments.slice(0, i + 1).join("/"))}>{s}</button>
          </span>
        ))}
      </nav>

      <div className={styles.toolbar}>
        <button className={styles.button} onClick={newFolder} disabled={busy || !root || readOnly}>{t("files.newFolder")}</button>
        <button className={styles.secondary} onClick={newFile} disabled={busy || !root || readOnly}>{t("files.newFile")}</button>
        <label className={styles.secondary} aria-disabled={readOnly} style={{ display: "inline-flex", alignItems: "center" }}>
          {t("files.upload")}
          <input type="file" multiple hidden disabled={readOnly} onChange={(e) => { if (e.target.files?.length) void upload(e.target.files); e.target.value = ""; }} />
        </label>
        <button className={styles.secondary} disabled={!selected.length} onClick={() => void archive()}>
          {t("files.archive")}{selected.length ? ` (${selected.length})` : ""}
        </button>
        {path !== "." && (
          <button className={styles.secondary} onClick={() => setPath(path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : ".")}>
            {t("files.up")}
          </button>
        )}
      </div>

      {noRoots && <div className={styles.card}><p className={styles.muted}>{t("files.noRoots")}</p></div>}
      {error && <p className={styles.error} role="alert">{error}</p>}
      {list.isPending && <div className={styles.card} aria-busy="true"><SkeletonTable rows={6} cols={5} label={t("files.loading")} /></div>}
      {list.isError && <LoadError message={t("files.loadFailed")} onRetry={() => void list.refetch()} />}
      {list.data && entries.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("files.empty")}</p></div>}
      {entries.length > 0 && visible.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("files.noMatch")}</p></div>}

      {visible.length > 0 && (
        <div className={styles.tableWrap}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th aria-label={t("files.select")} />
                <th>{t("files.name")}</th>
                <th>{t("files.size")}</th>
                <th>{t("files.modified")}</th>
                <th aria-label={t("files.actions")} />
              </tr>
            </thead>
            <tbody>
              {visible.map((e) => (
                <tr key={e.path} className={open?.path === e.path ? styles.rowActive : ""}>
                  <td><label className={styles.checkHit}><input type="checkbox" checked={selected.includes(e.path)} onChange={() => toggle(e.path)} aria-label={e.name} /></label></td>
                  <td>
                    <span className={styles.entryName}>
                      <span aria-hidden="true">{fileGlyph(e.name, e.dir, e.link)}</span>
                      {e.dir ? (
                        <button className={styles.link} onClick={() => setPath(e.path)}>{e.name}</button>
                      ) : e.link ? (
                        <span className={styles.muted}>{e.name}</span>
                      ) : (
                        <button className={styles.link} onClick={() => setOpen({ path: e.path, name: e.name })}>{e.name}</button>
                      )}
                    </span>
                  </td>
                  <td className={styles.nowrap}>{e.dir ? "—" : fmtBytes(Number(e.size))}</td>
                  <td className={`${styles.muted} ${styles.nowrap}`}>{fmtDate(e.modifiedAt)}</td>
                  <td>
                    <span className={styles.rowActions}>
                      {/* The row actions are icon-only: title is the tooltip, aria-label the name a screen reader says. */}
                      {!e.dir && <button className={styles.iconButton} title={t("files.open")} aria-label={t("files.open")} onClick={() => setOpen({ path: e.path, name: e.name })}>↗</button>}
                      {!e.dir && <a className={styles.iconButton} title={t("files.download")} aria-label={t("files.download")} href={fileDownloadUrl(root, e.path)}>⤓</a>}
                      {!e.dir && /\.zip$/i.test(e.name) && (
                        <button className={styles.iconButton} title={t("files.extract")} aria-label={t("files.extract")} onClick={() => extract(e.path, e.name)} disabled={busy || readOnly}>⧉</button>
                      )}
                      {e.dir && canShare && rootPath && (
                        <button
                          className={styles.iconButton}
                          title={t("files.share")}
                          aria-label={t("files.share")}
                          onClick={() => setSharing({ abs: `${rootPath}/${e.path}`, name: e.name })}
                          disabled={busy}
                        >
                          ⤴
                        </button>
                      )}
                      <button className={styles.iconButton} title={t("files.rename")} aria-label={t("files.rename")} onClick={() => rename(e.path, e.name)} disabled={busy || readOnly}>✎</button>
                      <button className={styles.iconButton} title={t("files.delete")} aria-label={t("files.delete")} onClick={() => remove(e.path, e.name, e.dir)} disabled={busy || readOnly}>✕</button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {list.hasNextPage && (
        <button className={styles.secondary} onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
          {list.isFetchingNextPage ? t("files.loading") : t("files.more")}
        </button>
      )}

      {open && (
        <FileViewer key={`${root}:${open.path}`} root={root} path={open.path} name={open.name}
                    onClose={() => setOpen(null)} onSaved={() => void qc.invalidateQueries({ queryKey: ["files"] })} />
      )}

      {sharing && <ShareFolder path={sharing.abs} name={sharing.name} onClose={() => setSharing(null)} />}
    </section>
  );
}
