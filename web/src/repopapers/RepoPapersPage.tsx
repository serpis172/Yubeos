import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useT } from "../i18n";
import { getPapers, getRepos, getTopics, refreshRepoPapers, setRepoState } from "../lib/api";
import styles from "../pages/Page.module.css";

const WINDOWS = ["7d", "30d", "90d", "180d"] as const;

/** Repo-Papers (docs/modules/repo-papers.md, Phase 8): deterministic rankings over cached snapshots. */
export function RepoPapersPage() {
  const t = useT();
  const qc = useQueryClient();
  const [tab, setTab] = useState<"repos" | "papers">("repos");
  const [window, setWindow] = useState<string>("7d");
  const [topic, setTopic] = useState("");
  const [state, setState] = useState<Record<string, string>>({});

  useEffect(() => { document.title = `${t("rp.title")} · Yubeos`; }, [t]);

  const topics = useQuery({ queryKey: ["rp-topics"], queryFn: ({ signal }) => getTopics(signal) });
  const repos = useQuery({
    queryKey: ["rp-repos", window, topic], queryFn: ({ signal }) => getRepos(window, topic, "trending", signal),
    enabled: tab === "repos",
  });
  const papers = useQuery({
    queryKey: ["rp-papers", window, topic], queryFn: ({ signal }) => getPapers(window, topic, "hot", signal),
    enabled: tab === "papers",
  });

  useEffect(() => {
    const s = (tab === "repos" ? repos.data?.state : papers.data?.state) ?? {};
    setState(s);
  }, [tab, repos.data, papers.data]);

  const mark = async (id: string, next: "saved" | "hidden" | "read" | "") => {
    await setRepoState(id, next);
    setState((cur) => ({ ...cur, [id]: next }));
  };
  const refresh = async () => {
    await refreshRepoPapers();
    void qc.invalidateQueries({ queryKey: ["rp-repos"] });
    void qc.invalidateQueries({ queryKey: ["rp-papers"] });
  };

  const hidden = (id: string) => state[id] === "hidden";
  const list = tab === "repos" ? repos : papers;
  const updated = tab === "repos" ? repos.data?.updatedAt : papers.data?.updatedAt;

  return (
    <section className={styles.page}>
      <h1>{t("rp.title")}</h1>

      <div className={styles.row} role="tablist">
        <button className={tab === "repos" ? styles.button : styles.secondary} role="tab" aria-selected={tab === "repos"} onClick={() => setTab("repos")}>
          {t("rp.repos")}
        </button>
        <button className={tab === "papers" ? styles.button : styles.secondary} role="tab" aria-selected={tab === "papers"} onClick={() => setTab("papers")}>
          {t("rp.papers")}
        </button>
        <span className={styles.grow} />
        <button className={styles.secondary} onClick={() => void refresh()}>{t("rp.window")} ↻</button>
      </div>

      <div className={styles.row}>
        {WINDOWS.map((w) => (
          <button key={w} className={window === w ? styles.button : styles.secondary} onClick={() => setWindow(w)}>{w}</button>
        ))}
        <label>{t("rp.topic")}
          <select value={topic} onChange={(e) => setTopic(e.target.value)}>
            <option value="">{t("rp.allTopics")}</option>
            {(topics.data?.items ?? []).map((tp) => <option key={tp.id} value={tp.id}>{tp.name}</option>)}
          </select>
        </label>
      </div>

      {list.isPending && <div className={styles.card} aria-busy="true">{t("rp.loading")}</div>}
      {list.isError && <p className={styles.error} role="alert">{t("rp.loadFailed")}</p>}
      {updated && <p className={styles.muted}>{t("rp.updated", { when: new Date(updated).toLocaleString() })}</p>}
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
                {Number(r.deltaStars ?? 0) > 0 ? ` · ${t("rp.starsDelta", { delta: r.deltaStars ?? 0, window })}` : ""}
                {r.estimated ? ` · ${t("rp.estimated")}` : ""}
                {r.license ? ` · ${r.license}` : ""}
              </span>
            </div>
            <span className={styles.pill}>{Number(r.score).toFixed(2)}</span>
            <button className={styles.link} onClick={() => void mark(String(r.id), state[String(r.id)] === "saved" ? "" : "saved")}>
              {state[String(r.id)] === "saved" ? t("rp.saved") : t("rp.save")}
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
            <button className={styles.link} onClick={() => void mark(String(p.id), "hidden")}>{t("rp.hide")}</button>
          </li>
        ))}
      </ul>
    </section>
  );
}
