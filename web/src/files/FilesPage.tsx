import { useEffect, useMemo, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, deleteEntry, downloadArchive, fileDownloadUrl, getFileRoots, listFiles, makeDirectory,
  renameEntry, uploadFile } from "../lib/api";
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

/** File Explorer (docs/modules/files.md): one root at a time, fold-in table, atomic uploads, streamed ZIP. */
export function FilesPage() {
  const t = useT();
  const qc = useQueryClient();
  const roots = useQuery({ queryKey: ["file-roots"], queryFn: ({ signal }) => getFileRoots(signal) });
  const [root, setRoot] = useState("");
  const [path, setPath] = useState(".");
  const [selected, setSelected] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!root && roots.data?.roots.length) setRoot(roots.data.roots[0]!.id);
  }, [root, roots.data]);
  useEffect(() => { document.title = `${t("files.title")} · Yubeos`; }, [t]);
  // A selection belongs to one folder: never carry it into another (the ZIP would pick the wrong items).
  useEffect(() => { setSelected([]); }, [root, path]);

  // The server pages large folders (cursor = last name of the previous page): keep fetching on demand.
  const list = useInfiniteQuery({
    queryKey: ["files", root, path],
    queryFn: ({ pageParam, signal }) => listFiles(root, path, { after: pageParam || undefined }, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: !!root,
  });
  const entries = useMemo(() => list.data?.pages.flatMap((p) => p.entries) ?? [], [list.data]);
  const segments = useMemo(() => (path === "." ? [] : path.split("/")), [path]);
  // files.roots mode: ro — the server refuses the writes too, this only hides buttons that cannot work.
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

  return (
    <section className={styles.page}>
      <h1>{t("files.title")}</h1>

      <div className={styles.row}>
        <label>{t("files.roots")}
          <select value={root} onChange={(e) => { setRoot(e.target.value); setPath("."); }} aria-label={t("files.roots")}>
            {(roots.data?.roots ?? []).map((r) => <option key={r.id} value={r.id}>{r.label}</option>)}
          </select>
        </label>
        {readOnly && <span className={styles.muted} title={t("files.readOnlyHint")}>{t("files.readOnly")}</span>}
        <nav aria-label={t("files.breadcrumb")} className={styles.muted}>
          <button className={styles.link} onClick={() => setPath(".")}>/</button>
          {segments.map((s, i) => (
            <span key={s + i}>
              <button className={styles.link} onClick={() => setPath(segments.slice(0, i + 1).join("/"))}>{s}</button>
              <span>/</span>
            </span>
          ))}
        </nav>
      </div>

      <div className={styles.row}>
        <button className={styles.button} onClick={newFolder} disabled={busy || !root || readOnly}>{t("files.newFolder")}</button>
        <label className={styles.button} aria-disabled={readOnly}>
          {t("files.upload")}
          <input type="file" multiple hidden disabled={readOnly} onChange={(e) => { if (e.target.files?.length) void upload(e.target.files); e.target.value = ""; }} />
        </label>
        <button className={styles.button} disabled={!selected.length} onClick={() => void archive()}>
          {t("files.archive")}
        </button>
        {path !== "." && (
          <button className={styles.secondary} onClick={() => setPath(path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : ".")}>
            {t("files.up")}
          </button>
        )}
      </div>

      {noRoots && <div className={styles.card}><p className={styles.muted}>{t("files.noRoots")}</p></div>}
      {error && <p className={styles.error} role="alert">{error}</p>}
      {list.isPending && <div className={styles.card} aria-busy="true">{t("files.loading")}</div>}
      {list.isError && <p className={styles.error} role="alert">{t("files.loadFailed")}</p>}
      {list.data && entries.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("files.empty")}</p></div>}

      {entries.length > 0 && (
        <table className={styles.table}>
          <thead>
            <tr><th aria-label={t("files.select")} /><th>{t("files.name")}</th><th>{t("files.size")}</th><th>{t("files.modified")}</th><th aria-label={t("files.actions")} /></tr>
          </thead>
          <tbody>
            {entries.map((e) => (
              <tr key={e.path}>
                <td><input type="checkbox" checked={selected.includes(e.path)} onChange={() => toggle(e.path)} aria-label={e.name} /></td>
                <td>
                  {e.dir ? (
                    <button className={styles.link} onClick={() => setPath(e.path)}>📁 {e.name}</button>
                  ) : e.link ? (
                    <span className={styles.muted}>🔗 {e.name}</span>
                  ) : (
                    <a href={fileDownloadUrl(root, e.path)}>{e.name}</a>
                  )}
                </td>
                <td>{e.dir ? "—" : fmtBytes(Number(e.size))}</td>
                <td className={styles.muted}>{fmtDate(e.modifiedAt)}</td>
                <td className={styles.row}>
                  <button className={styles.link} onClick={() => rename(e.path, e.name)} disabled={busy || readOnly}>{t("files.rename")}</button>
                  <button className={styles.link} onClick={() => remove(e.path, e.name, e.dir)} disabled={busy || readOnly}>{t("files.delete")}</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {list.hasNextPage && (
        <button className={styles.secondary} onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
          {list.isFetchingNextPage ? t("files.loading") : t("files.more")}
        </button>
      )}
    </section>
  );
}
