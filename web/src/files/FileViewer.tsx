import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, fileDownloadUrl, getFileContent, saveFileContent } from "../lib/api";
import { useFocusTrap } from "../lib/useFocusTrap";
import { renderMarkdown } from "./markdown";
import styles from "./FileViewer.module.css";

/** What the viewer does with a file, decided from its name and MIME type. */
type Kind = "markdown" | "json" | "csv" | "text" | "image" | "pdf" | "audio" | "video" | "binary";

const IMAGE = /\.(png|jpe?g|gif|webp|svg|bmp|avif|ico)$/i;
const TEXT = /\.(md|markdown|txt|log|conf|cfg|ini|env|toml|yaml|yml|json|jsonc|js|jsx|ts|tsx|css|scss|html|htm|xml|sh|bash|zsh|fish|ps1|py|rb|go|rs|c|h|cc|cpp|hpp|java|kt|swift|php|pl|lua|sql|csv|tsv|m3u|service|lock|gitignore|dockerfile|makefile)$/i;

function kindOf(name: string, mime: string): Kind {
  if (IMAGE.test(name)) return "image";
  if (/\.pdf$/i.test(name)) return "pdf";
  if (/^audio\//.test(mime) || /\.(mp3|flac|wav|ogg|m4a|aac)$/i.test(name)) return "audio";
  if (/^video\//.test(mime) || /\.(mp4|webm|mkv|mov|avi)$/i.test(name)) return "video";
  if (/\.(md|markdown)$/i.test(name)) return "markdown";
  if (/\.(csv|tsv)$/i.test(name)) return "csv";
  if (/\.(json|jsonc)$/i.test(name) || mime === "application/json") return "json";
  if (TEXT.test(name) || /^text\//.test(mime)) return "text";
  return "binary";
}

const fmtBytes = (n: number): string => {
  const units = ["B", "KiB", "MiB", "GiB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
};

/** A small CSV/TSV table: the first row is the header, more than 200 rows or 12 columns is a note, not a table. */
function CsvPreview({ text, sep }: { text: string; sep: string }) {
  const rows = useMemo(
    () => text.split(/\r?\n/).filter((l) => l.trim()).map((l) => l.split(sep)).slice(0, 201),
    [text, sep],
  );
  const wide = rows.some((r) => r.length > 12);
  return (
    <div className={styles.preview}>
      <table>
        <thead>
          <tr>{rows[0]?.slice(0, 12).map((c, i) => <th key={i}>{c}</th>)}</tr>
        </thead>
        <tbody>
          {rows.slice(1, 200).map((r, i) => (
            <tr key={i}>{r.slice(0, 12).map((c, j) => <td key={j}>{c}</td>)}</tr>
          ))}
        </tbody>
      </table>
      {wide && <p className={styles.note}>…</p>}
    </div>
  );
}

type Draft = { text: string; baseline: string; etag: string; tab: "source" | "preview"; saved: boolean; stale: boolean };

interface Props {
  root: string;
  path: string;
  name: string;
  onClose: () => void;
  onSaved?: () => void;
}

/**
 * File viewer and editor (docs/modules/files.md §5). Text is edited in place and saved atomically with the ETag it was
 * opened with; images, PDF, audio and video are fetched as a blob, so nothing is ever rendered from the Yubeos origin
 * with a document content type.
 */
export function FileViewer({ root, path, name, onClose, onSaved }: Props) {
  const t = useT();
  const q = useQuery({
    queryKey: ["file-content", root, path],
    queryFn: ({ signal }) => getFileContent(root, path, signal),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const kind = kindOf(name, q.data?.mime ?? "");
  // One draft holds every edit. A field the user did not touch falls back to the file as loaded, so a refetch after
  // a save keeps the other edits. The caller mounts one viewer per file (key), so a draft never crosses files.
  const [draft, setDraft] = useState<Draft | null>(null);
  const text = draft?.text ?? q.data?.content ?? "";
  const baseline = draft?.baseline ?? q.data?.content ?? "";
  const etag = draft?.etag ?? q.data?.etag ?? "";
  const saved = draft?.saved ?? false;
  const stale = draft?.stale ?? false;
  const tab = draft?.tab ?? (kind === "markdown" || kind === "csv" ? "preview" : "source");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [wrap, setWrap] = useState(false);
  const gutter = useRef<HTMLPreElement>(null);
  const area = useRef<HTMLTextAreaElement>(null);

  const patch = useCallback((p: Partial<Draft>) => setDraft((prev) => ({
    text: prev?.text ?? q.data?.content ?? "",
    baseline: prev?.baseline ?? q.data?.content ?? "",
    etag: prev?.etag ?? q.data?.etag ?? "",
    tab: prev?.tab ?? (kind === "markdown" || kind === "csv" ? "preview" : "source"),
    saved: prev?.saved ?? false,
    stale: prev?.stale ?? false,
    ...p,
  })), [kind, q.data?.content, q.data?.etag]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const dirty = !!q.data && !q.data.binary && baseline !== text;
  const lines = useMemo(() => text.split("\n").length, [text]);
  const editable = !!q.data && !q.data.binary && q.data.writable && !q.data.truncated;

  const save = useCallback(async () => {
    if (!q.data || !editable || saving) return;
    setSaving(true); setError(""); patch({ stale: false });
    try {
      const next = await saveFileContent({ root, path, content: text, etag });
      patch({ etag: next.etag, baseline: text, saved: true }); // the editor now matches the disk
      onSaved?.();
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) patch({ stale: true });
      else setError(e instanceof ApiError ? e.message : t("files.actionFailed"));
    } finally {
      setSaving(false);
    }
  }, [editable, etag, onSaved, patch, path, q.data, root, saving, t, text]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
        e.preventDefault();
        void save();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [save]);

  // Binary previews are fetched as a blob: the download route serves application/octet-stream, and a blob URL keeps
  // the renderer of that type away from the page's origin.
  const [blobURL, setBlobURL] = useState("");
  useEffect(() => {
    if (!q.data || !["image", "pdf", "audio", "video"].includes(kind)) return;
    let url = "";
    let cancelled = false;
    void fetch(fileDownloadUrl(root, path), { credentials: "same-origin" })
      .then((r) => (r.ok ? r.blob() : Promise.reject(new Error(String(r.status)))))
      .then((b) => {
        if (cancelled) return;
        url = URL.createObjectURL(b);
        setBlobURL(url);
      })
      .catch(() => { if (!cancelled) setError(t("files.previewFailed")); });
    return () => { cancelled = true; if (url) URL.revokeObjectURL(url); };
  }, [kind, path, q.data, root, t]);

  const preview = kind === "markdown"
    ? <div className={styles.preview} dangerouslySetInnerHTML={{ __html: renderMarkdown(text) }} />
    : kind === "csv"
      ? <CsvPreview text={text} sep={name.toLowerCase().endsWith(".tsv") ? "\t" : ","} />
      : null;

  const trap = useFocusTrap<HTMLDivElement>(true);

  return (
    <div className={styles.backdrop} role="presentation" onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div ref={trap} tabIndex={-1} className={styles.panel} role="dialog" aria-modal="true" aria-label={name}>
        <div className={styles.head}>
          <div className={styles.title}>
            <strong>{name}</strong>
            <span>{[path, q.data ? fmtBytes(q.data.size) : "", q.data ? new Date(q.data.modifiedAt).toLocaleString() : ""].filter(Boolean).join(" · ")}</span>
          </div>
          <span className={styles.spacer} />
          <div className={styles.row}>
            {editable && (
              <button className={styles.button} onClick={() => void save()} disabled={!dirty || saving}>
                {saving ? t("files.saving") : t("files.save")}
              </button>
            )}
            <a className={styles.secondary} href={fileDownloadUrl(root, path)}>{t("files.download")}</a>
            <button className={styles.secondary} onClick={onClose}>{t("files.close")}</button>
          </div>
        </div>

        {(kind === "markdown" || kind === "csv") && (
          <div className={styles.tabs} role="tablist">
            <button role="tab" aria-selected={tab === "preview"} className={`${styles.tab} ${tab === "preview" ? styles.tabActive : ""}`} onClick={() => patch({ tab: "preview" })}>
              {t("files.preview")}
            </button>
            <button role="tab" aria-selected={tab === "source"} className={`${styles.tab} ${tab === "source" ? styles.tabActive : ""}`} onClick={() => patch({ tab: "source" })}>
              {t("files.source")}
            </button>
          </div>
        )}

        <div className={styles.body}>
          {q.isPending && <p className={styles.note}>{t("files.loading")}</p>}
          {q.isError && <p className={`${styles.note} ${styles.error}`} role="alert">{t("files.loadFailed")}</p>}

          {q.data?.binary && (kind === "image" || kind === "pdf" || kind === "audio" || kind === "video") && (
            <div className={styles.media}>
              {blobURL && kind === "image" && <img src={blobURL} alt={name} />}
              {blobURL && kind === "pdf" && <iframe src={blobURL} title={name} />}
              {/* The user's own media cannot carry a caption track: there is nothing to transcribe it from. */}
              {/* eslint-disable-next-line jsx-a11y/media-has-caption */}
              {blobURL && kind === "audio" && <audio src={blobURL} controls />}
              {/* eslint-disable-next-line jsx-a11y/media-has-caption */}
              {blobURL && kind === "video" && <video src={blobURL} controls />}
            </div>
          )}
          {q.data?.binary && kind === "binary" && (
            <p className={styles.note}>{t("files.binaryHint")}</p>
          )}

          {q.data && !q.data.binary && (
            <>
              {q.data.truncated && <p className={`${styles.note} ${styles.warn}`}>{t("files.truncatedHint")}</p>}
              {tab === "preview" && preview}
              {(tab === "source" || !preview) && (
                <div className={styles.editor}>
                  <pre className={styles.gutter} ref={gutter} aria-hidden="true">
                    {Array.from({ length: lines }, (_, i) => i + 1).join("\n")}
                  </pre>
                  <textarea
                    ref={area}
                    className={`${styles.textarea} ${wrap ? styles.textareaWrap : ""}`}
                    value={text}
                    spellCheck={false}
                    aria-label={name}
                    onChange={(e) => patch({ text: e.target.value, saved: false })}
                    onScroll={(e) => { if (gutter.current) gutter.current.scrollTop = e.currentTarget.scrollTop; }}
                  />
                </div>
              )}
            </>
          )}

          {stale && (
            <p className={`${styles.note} ${styles.warn}`} role="alert">
              {t("files.stale")}{" "}
              <button className={styles.secondary} onClick={() => { setDraft(null); void q.refetch(); }}>{t("files.reload")}</button>
            </p>
          )}
          {error && <p className={`${styles.note} ${styles.error}`} role="alert">{error}</p>}
        </div>

        <div className={`${styles.status} ${dirty ? styles.dirty : ""}`}>
          <span className={styles.dot} aria-hidden="true" />
          <span>{q.data?.writable ? (dirty ? t("files.unsaved") : saved ? t("files.saved") : t("files.upToDate")) : t("files.fileReadOnly")}</span>
          <span>{t("files.lines", { count: lines })}</span>
          {!q.data?.binary && (
            <button className={styles.secondary} onClick={() => setWrap((w) => !w)}>
              {wrap ? t("files.noWrap") : t("files.wrap")}
            </button>
          )}
          <span className={styles.spacer} />
          <span>{t("files.mime", { mime: q.data?.mime ?? "" })}</span>
        </div>
      </div>
    </div>
  );
}
