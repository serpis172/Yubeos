import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, addLibraryItem, deleteLibraryItem, listLibrary } from "../lib/client";
import { SkeletonTable } from "../components/Skeleton";
import { Badge } from "../components";
import styles from "../pages/Page.module.css";

type Sort = "recent" | "oldest" | "title";

/** The caller's own library: links, repositories and papers with notes and tags, searchable and sortable. Private to the
 *  account (docs/modules/repo-papers.md §7). */
export function Library() {
  const t = useT();
  const qc = useQueryClient();
  const [query, setQuery] = useState("");
  const [tag, setTag] = useState("");
  const [sort, setSort] = useState<Sort>("recent");
  const [title, setTitle] = useState("");
  const [url, setUrl] = useState("");
  const [note, setNote] = useState("");
  const [tags, setTags] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const items = useQuery({ queryKey: ["rp-library", query, tag, sort], queryFn: ({ signal }) => listLibrary(query, tag, sort, signal) });
  const knownTags = Array.from(new Set((items.data?.items ?? []).flatMap((i) => i.tags))).sort();

  const add = async () => {
    setBusy(true); setError("");
    try {
      await addLibraryItem({ title, url, note, tags: tags.split(",").map((s) => s.trim()).filter(Boolean) });
      setTitle(""); setUrl(""); setNote(""); setTags("");
      await qc.invalidateQueries({ queryKey: ["rp-library"] });
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("rp.libraryError"));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (id: number) => {
    if (!window.confirm(t("rp.libraryDeleteConfirm"))) return;
    setError("");
    try {
      await deleteLibraryItem(id);
      await qc.invalidateQueries({ queryKey: ["rp-library"] });
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("rp.libraryError"));
    }
  };

  return (
    <div className={styles.card}>
      <h2>{t("rp.libraryTitle")}</h2>
      <p className={styles.hint}>{t("rp.libraryIntro")}</p>

      <div className={styles.row}>
        <input type="search" value={query} onChange={(e) => setQuery(e.target.value)}
          placeholder={t("rp.librarySearch")} aria-label={t("rp.librarySearch")} />
        <select value={tag} onChange={(e) => setTag(e.target.value)} aria-label={t("rp.libraryTag")}>
          <option value="">{t("rp.libraryAllTags")}</option>
          {knownTags.map((tg) => <option key={tg} value={tg}>{tg}</option>)}
        </select>
        <select value={sort} onChange={(e) => setSort(e.target.value as Sort)} aria-label={t("rp.librarySort")}>
          <option value="recent">{t("rp.librarySortRecent")}</option>
          <option value="oldest">{t("rp.librarySortOldest")}</option>
          <option value="title">{t("rp.librarySortTitle")}</option>
        </select>
      </div>

      {error && <p className={styles.error} role="alert">{error}</p>}
      {items.isError && <p className={styles.error} role="alert">{t("rp.libraryError")}</p>}
      {items.isPending && <SkeletonTable rows={4} cols={3} label={t("rp.loading")} />}
      {items.data && items.data.items.length === 0 && <p className={styles.muted}>{t("rp.libraryEmpty")}</p>}

      <ul className={styles.list}>
        {(items.data?.items ?? []).map((it) => (
          <li key={it.id} className={styles.item}>
            <div className={styles.grow}>
              <strong><a href={it.url} target="_blank" rel="noopener noreferrer">{it.title}</a></strong>
              {it.note && <span className={styles.muted}>{it.note}</span>}
              <span className={styles.row}>
                {it.tags.map((tg) => <Badge key={tg}>{tg}</Badge>)}
                <span className={styles.muted}>{it.kind} · {new Date(it.updatedAt).toLocaleDateString()}</span>
              </span>
            </div>
            <button className={styles.link} onClick={() => void remove(it.id)}>{t("rp.libraryDelete")}</button>
          </li>
        ))}
      </ul>

      <div className={styles.panel}>
        <div className={styles.row}>
          <label>{t("rp.libraryFieldTitle")}
            <input value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
          </label>
          <label>{t("rp.libraryFieldUrl")}
            <input value={url} maxLength={2048} placeholder="https://" onChange={(e) => setUrl(e.target.value)} />
          </label>
        </div>
        <div className={styles.row}>
          <label>{t("rp.libraryFieldNote")}
            <input value={note} maxLength={2000} onChange={(e) => setNote(e.target.value)} />
          </label>
          <label>{t("rp.libraryFieldTags")}
            <input value={tags} onChange={(e) => setTags(e.target.value)} placeholder="zfs, storage" />
          </label>
        </div>
        <button className={styles.button} disabled={busy || !title || !url} onClick={() => void add()}>
          {t("rp.libraryAdd")}
        </button>
      </div>
    </div>
  );
}
