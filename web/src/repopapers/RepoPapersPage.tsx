import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { ApiError, addLibraryItem, getPapers, getRepos, getRepoSources, getTopics, refreshRepoPapers, setRepoSource, setRepoState } from "../lib/api";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";
import { Library } from "./Library";

const WINDOWS = ["7d", "30d", "90d", "180d"] as const;

/** A source that never ran reports the zero timestamp (year 1), not a missing field: read it as "never". */
function when(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1 ? "" : d.toLocaleString();
}

/** Repo-Papers (docs/modules/repo-papers.md, Phase 8): deterministic rankings over cached snapshots. */
export function RepoPapersPage() {
  const t = useT();
  const qc = useQueryClient();
  const [tab, setTab] = useState<"repos" | "papers">("repos");
  const [period, setPeriod] = useState<string>("7d");
  const [topic, setTopic] = useState("");
  const [marks, setMarks] = useState<{ key: string; byId: Record<string, string> }>({ key: "", byId: {} });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [inLibrary, setInLibrary] = useState<Record<string, boolean>>({});

  useEffect(() => { document.title = `${t("rp.title")} · Yubeos`; }, [t]);

  const topics = useQuery({ queryKey: ["rp-topics"], queryFn: ({ signal }) => getTopics(signal) });
  const repos = useQuery({
    queryKey: ["rp-repos", period, topic], queryFn: ({ signal }) => getRepos(period, topic, "trending", signal),
    enabled: tab === "repos",
  });
  const papers = useQuery({
    queryKey: ["rp-papers", period, topic], queryFn: ({ signal }) => getPapers(period, topic, "hot", signal),
    enabled: tab === "papers",
  });

  // Server state for the current list, with the marks made here on top of it.
  const listKey = `${tab}|${period}|${topic}`;
  const base = (tab === "repos" ? repos.data?.state : papers.data?.state) ?? {};
  const state = marks.key === listKey ? { ...base, ...marks.byId } : base;

  const mark = async (id: string, next: "saved" | "hidden" | "read" | "") => {
    setError("");
    try {
      await setRepoState(id, next);
      setMarks((cur) => ({ key: listKey, byId: { ...(cur.key === listKey ? cur.byId : {}), [id]: next } }));
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("rp.actionFailed"));
    }
  };
  const refresh = async () => {
    setBusy(true); setError("");
    try {
      const res = await refreshRepoPapers();
      if (!res.ok) setError(t("rp.refreshFailed", { error: res.error ?? "" }));
      void qc.invalidateQueries({ queryKey: ["rp-repos"] });
      void qc.invalidateQueries({ queryKey: ["rp-papers"] });
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("rp.refreshFailed", { error: "" }));
    } finally { setBusy(false); }
  };

  // Saving a result copies it into the caller's own library (docs/modules/repo-papers.md §6.1): the ranked list is
  // rewritten on every refresh, the library is the shelf that survives.
  const saveToLibrary = async (key: string, title: string, url: string, kind: "repo" | "paper") => {
    setError("");
    try {
      await addLibraryItem({ title, url, kind });
      setInLibrary((cur) => ({ ...cur, [key]: true }));
      void qc.invalidateQueries({ queryKey: ["rp-library"] });
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("rp.libraryError"));
    }
  };

  const hidden = (id: string) => state[id] === "hidden";
  const list = tab === "repos" ? repos : papers;
  const updated = when(tab === "repos" ? repos.data?.updatedAt : papers.data?.updatedAt);

  return (
    <section className={styles.page}>
      <h1>{t("rp.title")}</h1>

      <Library />

      <div className={styles.row}>
        {/* Only tabs may sit in a tablist (axe aria-required-children): the buttons below the tabs are brothers. */}
        <div className={styles.row} role="tablist" aria-label={t("rp.title")}>
          <button className={tab === "repos" ? styles.button : styles.secondary} role="tab" aria-selected={tab === "repos"} onClick={() => setTab("repos")}>
            {t("rp.repos")}
          </button>
          <button className={tab === "papers" ? styles.button : styles.secondary} role="tab" aria-selected={tab === "papers"} onClick={() => setTab("papers")}>
            {t("rp.papers")}
          </button>
        </div>
        <SourcesButton />
        <span className={styles.grow} />
        <button className={styles.secondary} disabled={busy} onClick={() => void refresh()}>{busy ? t("rp.refreshing") : `${t("rp.refresh")} ↻`}</button>
      </div>

      <div className={styles.row}>
        <div className={styles.row} role="group" aria-label={t("rp.window")}>
          {WINDOWS.map((w) => (
            <button key={w} className={period === w ? styles.button : styles.secondary} aria-pressed={period === w} onClick={() => setPeriod(w)}>{w}</button>
          ))}
        </div>
        <label>{t("rp.topic")}
          <select value={topic} onChange={(e) => setTopic(e.target.value)}>
            <option value="">{t("rp.allTopics")}</option>
            {(topics.data?.items ?? []).map((tp) => <option key={tp.id} value={tp.id}>{tp.name}</option>)}
          </select>
        </label>
      </div>

      {error && <p className={styles.error} role="alert">{error}</p>}
      {list.isPending && <div className={styles.card} aria-busy="true"><SkeletonTable rows={6} cols={4} label={t("rp.loading")} /></div>}
      {list.isError && <LoadError message={t("rp.loadFailed")} onRetry={() => void list.refetch()} />}
      {updated && <p className={styles.muted}>{t("rp.updated", { when: updated })}</p>}
      {list.data && (tab === "repos" ? repos.data!.items.length : papers.data!.items.length) === 0 && (
        <div className={styles.card}><p className={styles.muted}>{t("rp.empty")}</p></div>
      )}

      <ul className={styles.list}>
        {tab === "repos" && (repos.data?.items ?? []).filter((r) => !hidden(String(r.id))).map((r) => (
          <li key={r.id} className={styles.item}>
            <div className={styles.grow}>
              <strong><a href={r.url} target="_blank" rel="noopener noreferrer">{r.name}</a></strong>
              <span className={styles.muted}>{r.description}</span>
              <span className={styles.muted}>
                {r.language ? `${r.language} · ` : ""}★ {r.stars}
                {Number(r.deltaStars ?? 0) > 0 ? ` · ${t("rp.starsDelta", { delta: r.deltaStars ?? 0, window: period })}` : ""}
                {r.estimated ? ` · ${t("rp.estimated")}` : ""}
                {r.license ? ` · ${r.license}` : ""}
              </span>
            </div>
            <span className={styles.pill}>{Number(r.score).toFixed(2)}</span>
            <button className={styles.link} onClick={() => void mark(String(r.id), state[String(r.id)] === "saved" ? "" : "saved")}>
              {state[String(r.id)] === "saved" ? t("rp.saved") : t("rp.save")}
            </button>
            <button className={styles.link} disabled={inLibrary[`repo:${r.id}`]}
              onClick={() => void saveToLibrary(`repo:${r.id}`, r.name ?? r.url ?? "", r.url ?? "", "repo")}>
              {inLibrary[`repo:${r.id}`] ? t("rp.librarySaved") : t("rp.librarySave")}
            </button>
            <button className={styles.link} onClick={() => void mark(String(r.id), "hidden")}>{t("rp.hide")}</button>
          </li>
        ))}
        {tab === "papers" && (papers.data?.items ?? []).filter((p) => !hidden(String(p.id))).map((p) => (
          <li key={p.id} className={styles.item}>
            <div className={styles.grow}>
              <strong><a href={p.url} target="_blank" rel="noopener noreferrer">{p.title}</a></strong>
              <span className={styles.muted}>
                {p.authors?.slice(0, 4).join(", ")}{p.venue ? ` · ${p.venue}` : ""}
                {p.published ? ` · ${new Date(p.published).toLocaleDateString()}` : ""}
              </span>
              <span className={styles.muted}>
                {p.tier === 1 ? t("rp.peerReviewed") : t("rp.preprint")}
                {p.hfUpvotes ? ` · ▲ ${p.hfUpvotes}` : ""}
                {p.citations ? ` · ${t("rp.citations", { n: p.citations })}` : ""}
              </span>
              {p.abstract && <details><summary className={styles.muted}>{t("rp.why")}</summary><p>{p.abstract}</p></details>}
            </div>
            <span className={styles.pill}>{Number(p.score).toFixed(2)}</span>
            {p.pdfUrl && <a className={styles.link} href={p.pdfUrl} target="_blank" rel="noopener noreferrer">PDF</a>}
            <button className={styles.link} onClick={() => void mark(String(p.id), state[String(p.id)] === "saved" ? "" : "saved")}>
              {state[String(p.id)] === "saved" ? t("rp.saved") : t("rp.save")}
            </button>
            <button className={styles.link} disabled={inLibrary[`paper:${p.id}`]}
              onClick={() => void saveToLibrary(`paper:${p.id}`, p.title ?? p.url ?? "", p.url ?? "", "paper")}>
              {inLibrary[`paper:${p.id}`] ? t("rp.librarySaved") : t("rp.librarySave")}
            </button>
            <button className={styles.link} onClick={() => void mark(String(p.id), "hidden")}>{t("rp.hide")}</button>
          </li>
        ))}
      </ul>
    </section>
  );
}

/**
 * The admin Sources panel (docs/modules/repo-papers.md §1): per-source freshness and the last error, next to the same
 * refresh button the list uses. It is fetched only when opened, so a non-administrator never sees a 403 on load.
 */
function SourcesButton() {
  const t = useT();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const sources = useQuery({
    queryKey: ["rp-sources"],
    queryFn: ({ signal }) => getRepoSources(signal),
    enabled: open,
    retry: false,
  });
  const toggle = async (name: string, enabled: boolean) => {
    setBusy(name); setError("");
    try {
      await setRepoSource(name, enabled);
      await qc.invalidateQueries({ queryKey: ["rp-sources"] });
    } catch {
      setError(t("rp.sourceFailed"));
    } finally {
      setBusy("");
    }
  };
  return (
    <>
      <button type="button" className={styles.secondary} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        {t("rp.sources")}
      </button>
      {open && (
        <div className={styles.card} aria-label={t("rp.sources")}>
          <p className={styles.muted}>{t("rp.sourcesHint")}</p>
          {sources.isError && <p className={styles.error} role="alert">{t("rp.sourcesAdmin")}</p>}
          {error && <p className={styles.error} role="alert">{error}</p>}
          {sources.data && (
            <ul className={styles.list}>
              {(sources.data.items ?? []).map((s) => (
                <li key={s.name} className={styles.item}>
                  <div className={styles.grow}>
                    <b>{s.name}</b>
                    <span className={styles.muted}>
                      {s.lastError
                        ? s.lastError
                        : s.lastFetch
                          ? t("rp.sourcesLast", { when: when(s.lastFetch) })
                          : t("rp.sourcesNever")}
                    </span>
                  </div>
                  {!s.enabled && <span className={`${styles.pill} ${styles.warn}`}>{t("rp.sourcesDisabled")}</span>}
                  <span className={`${styles.pill} ${s.lastError ? styles.fail : styles.ok}`}>
                    {s.lastError ? t("rp.sourcesError") : t("rp.sourcesOk")}
                  </span>
                  <button
                    type="button"
                    className={styles.secondary}
                    disabled={busy === s.name}
                    onClick={() => void toggle(s.name, !s.enabled)}
                  >
                    {s.enabled ? t("rp.sourceDisable") : t("rp.sourceEnable")}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </>
  );
}
