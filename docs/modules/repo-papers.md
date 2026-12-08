# Module: Repo-Papers

Route `/repo-papers` · Roles: user, admin (sources/tokens: admin) · Backend: `internal/repopapers` · API: [`/repopapers/*`](../API.md#repo-papers)

From the sketch: *"Search and organise the best repos of the week, month, 3 months, 6 months (more stars **and growing**) by topic"* and *"Search and organise papers from reliable sources — of interest / important / that people are talking about."*

Packaged as a **built-in first-party module** that uses the same internal module API as everything else (it is not delivered as a container add-on; it appears in the sidebar next to Add-ons). The Add-ons framework remains available for third-party equivalents.

## 1. Views

| View | Content |
|---|---|
| **Repos** | Window tabs `7 d · 30 d · 90 d · 180 d`; topic filter chips; sort `Trending` (default) / `Stars` / `New`; card per repo: name, description, language, topics, ★ total, **★ +Δ in window** (sparkline when snapshots exist), license, last push, link |
| **Papers** | Same windows and topic chips; sort `Hot` (default) / `Cited` / `New`; card: title, authors, venue/source badge (`preprint` vs `peer-reviewed`), date, abstract (collapsed), signals (HF upvotes, citations, citation velocity), links (abs/pdf/code repo when known) |
| **Topics** | CRUD of user topics (see §3) |
| **Sources** | Last refresh, last error and state per source (admin). As built: a read-only panel on `/repo-papers`, fetched only when opened; enabling/disabling a source and the GitHub token status still live in the configuration file (`repopapers.sources`, token file), and no UI changes them yet |
| **Why this rank?** | Drawer on each item showing the score breakdown — ranking is transparent and tunable |

User state per item: *saved*, *hidden*, *read* (stored per user in SQLite).

## 2. Sources and reliability tiers

| Source | Use | API | Auth | Trust tier |
|---|---|---|---|---|
| GitHub | repos, stars, topics, license | REST Search + **GraphQL** (batched snapshots) | optional PAT (strongly recommended: 5 000 req/h vs 60) | – |
| arXiv | preprints by category (e.g. `cs.LG`, `cs.CL`, `cs.CV`, `cs.DC`) | Atom API (≤ 1 req / 3 s per policy) | none | T2 (preprint) |
| Semantic Scholar | citations, influential citations, venue | Graph API | optional key | T1 signal provider |
| Hugging Face Daily Papers | community attention ("people are talking about it") | public JSON | none | attention signal |
| OpenAlex | venue/peer-review metadata, citation counts | REST | none (polite pool email) | T1 signal provider |

*Reliability tiers (configurable allow-list):* **T1** = peer-reviewed venue on the allow-list (e.g. NeurIPS, ICML, ICLR, ACL/EMNLP, CVPR, Nature/Science family, USENIX/OSDI/SOSP, …); **T2** = arXiv preprint (labelled as *not peer-reviewed*); **T3** = anything else (hidden by default). Papers Yubeos cannot place in a tier are never boosted by "reliability".

(Papers With Code is intentionally not a source: the service was folded into Hugging Face; its data is reachable through HF.)

- **Sources:** GitHub Search (`sort=stars`, 30 per topic query), the arXiv Atom API and Hugging Face Daily Papers (attention signal, merged by arXiv id); there is no Semantic Scholar or OpenAlex client, and the GitHub token is read from `repopapers.githubTokenFile`. Each parser is a pure function with fixtures, and a failing source is recorded in `Status()` without emptying the other list.

## 3. Topics

A **topic** is a saved query: `{id, name, githubTopics[], keywords[], languages[], arxivCategories[], minStars}`. Built-ins (editable, deletable): *AI/ML, LLM tooling, Self-hosting, Homelab/NAS, Rust, Go, DevOps, Security, Data engineering, Systems*. Matching for repos: any GitHub topic ∈ `githubTopics` OR keyword match in name/description/topics (case-insensitive, word-boundary). Matching for papers: arXiv category ∈ set OR keyword in title/abstract. Cheap deterministic matching — no ML dependency in 1.0.

## 4. Ranking (deterministic, documented)

**Repos.** For window *W* and a tracked repo *r*:

```
Δstars(W)  = stars_now − stars_at(now − W)          # from local snapshots
growth     = Δstars / max(stars_at(now − W), 50)     # relative growth, floor avoids tiny-base noise
score_trend = 0.55·norm(log1p(Δstars)) + 0.25·norm(growth) + 0.10·norm(log1p(forks Δ)) + 0.10·recency(pushedAt)
score_stars = norm(log1p(stars_now))                  # for the "Stars" sort
filters: not archived, not fork (configurable), minStars ≥ 50, pushedAt within 2·W, spam heuristics (see below)
```

`norm` = rank-percentile within the candidate set (robust to outliers). Weights are config (`repopapers.ranking.repo`), defaults above.

**Snapshots.** Daily GraphQL batch (aliased queries, 100 repos/request) for the **tracked set** = union of (a) top candidates from GitHub Search per topic/window, (b) repos already seen in the last 180 d, (c) user-saved. Cap 10 000 repos. Snapshot row: `(repo_id, date, stars, forks, open_issues, pushed_at)`.

**Cold start** (no snapshot history for *W*): fall back to *New-in-window* ranking via Search (`created:>=DATE sort:stars`) plus star-history estimation is **not** attempted (no API for it); UI labels such lists "estimated until N days of history exist" and the module back-fills naturally. Optional bootstrap import from a public aggregate is a later, clearly-labelled feature.

**Spam/quality heuristics:** stars-to-forks and stars-to-watchers anomaly, repo age < 3 d with > 1 000 stars, awesome-list/clone patterns (configurable deny-patterns), single-commit repos.

**Papers.**

```
score_hot = 0.35·norm(log1p(hf_upvotes))              # attention
          + 0.30·norm(log1p(citation_velocity))        # citations per month since publication (Semantic Scholar/OpenAlex)
          + 0.15·tier_bonus(T1=1.0, T2=0.5)            # reliability
          + 0.10·norm(github_stars_of_linked_repo)     # if a code repo is linked
          + 0.10·recency_decay(published, half-life 21 d)
```

For windows ≤ 30 d citations are sparse, so the effective weights are renormalised toward attention + recency (formula switch recorded in the breakdown). All inputs and weights appear in the *Why this rank?* drawer.

## 5. Scheduler, caching and etiquette

- In-process scheduler (as built: one loop): one combined refresh every 6 h from `rpRefreshLoop`, with no jitter, no initial refresh at startup and no mutual exclusion; GitHub and arXiv are fetched in the same pass, arXiv at most once every 3 s. There are no per-source schedules, no daily snapshot job, no HF job and no Semantic Scholar/OpenAlex enrichment.
- **HTTP (as built):** one `http.Client` with a 20 s timeout, `User-Agent: yubeos (+repo URL)`, and a 3 s pause between arXiv calls; a `429`/rate-limited answer is reported as an error with `Retry-After`. There are **no** conditional requests (ETag/If-Modified-Since), no per-host token bucket, no exponential back-off and no circuit breaker (all designed, not implemented).
- **Response caps:** the JSON/Atom decoders read the response body without an explicit size limit, and strings are not length-capped beyond the source data; abstracts are rendered as escaped text in the UI, never raw HTML.
- Offline: serves cache, shows `updated 3 h ago` badge; no errors surfaced beyond the Sources page.
- Privacy: no user data is sent to any source; the only identifier is the optional GitHub token you provide.

## 6. Limits and honesty

- "Growing" is only as good as the snapshot history; the UI shows history depth.
- Star counts can be gamed; heuristics reduce, not eliminate, this.
- "Reliable" is an allow-list judgement, exposed and editable — not a truth claim. Preprints are always labelled as such.
- No LLM summarisation in 1.0 (non-goal); an optional, user-configured summariser hook is considered post-1.0 and would live behind an add-on boundary.

## 6.1 Personal library

Besides the ranked feeds, every account has its own **library**: links, repositories and papers saved by hand, with a title, an absolute `http(s)` URL, an optional note and up to 8 tags. It is private — the API only ever reads or writes the caller's rows — and it is meant as an organised shelf rather than another feed:

- `GET /repopapers/library?q=&tag=&sort=recent|oldest|title` searches title, note, URL and tags, filters by one tag and orders by last update, oldest first or title;
- `POST /repopapers/library`, `PUT /repopapers/library/{id}` and `DELETE /repopapers/library/{id}` add, rewrite and remove one item; an item of another account is `404`;
- the page renders it as a card above the feeds: search box, tag filter, ordering select, the item list with links opening in a new tab, and a small add form; every repository and paper in the feeds carries a **Save to library** button that copies its title, URL and kind into the library;
- limits: 5 000 items per account, title 1–200 characters, URL ≤ 2048, note ≤ 2 000, tag ≤ 24 characters (`[A-Za-z0-9:_-.]`), kind `link|repo|paper` (default `link`).

Stored in `rp_library` (migration `0011_rp_library.sql`), one row per item with `username`, never shared with the saved/hidden/read state of the feeds.

## 7. Acceptance criteria (Phase 8)

1. Fixture-driven ranking tests (golden outputs) for each window and for the cold-start path.
2. With the network disabled, the module renders from cache without errors.
3. Rate-limit simulation: Yubeos stops before exhausting the GitHub budget and resumes after reset.
4. Adding a topic changes lists on next refresh without restart; hidden/saved items persist per user.
5. Score breakdown matches recomputation from stored inputs.

## 8. As-built notes (Phase 8)

- **Snapshots:** each refresh stores one row per repository in `rp_snapshots` (`repo_id`, `taken_at`, `stars`, `forks`, `pushed_at`). Papers have no snapshot table; their attention/citation numbers come from the cached paper JSON. Only the repository star delta is computed from history; the score breakdown is recomputed from those inputs at read time.
- **Ranking (`ranking.go`):** repository score = percentile ranks of star delta, growth, fork delta and recency, with the documented weight table; with no earlier snapshot the item is marked `estimated`, gets score 0 and is sorted after the scored ones. Papers use percentile attention (HF upvotes + comments as stored), citation velocity, venue tier, linked-repo stars and recency.
- **Cold start:** a fresh database starts empty. Nothing refreshes at startup, so the first lists stay empty until the 6 h tick or an admin `POST /repopapers/refresh`; requests never wait for the network and read the cache.
- **Sources:** GitHub Search (`sort=stars`, 30 per topic query) and the arXiv Atom API; there is no Semantic Scholar or OpenAlex client, and the GitHub token is read from `repopapers.githubTokenFile`. Each parser is a pure function with fixtures, and a failing source is recorded in `Status()` without emptying the other list.
- **Hugging Face Daily Papers (2026-12-08):** `HTTP.Attention` reads `https://huggingface.co/api/daily_papers?limit=100` once per refresh and `MergeAttention` blends it into the papers by arXiv id: an entry that is already there gets the higher of the two upvote/comment counts (the arXiv value is never lowered), and an entry only the daily list knows is added as a tier-2 preprint with `source: huggingface` and its arXiv links. Ids are normalised (URL form, `arXiv:` prefix, `vN` suffix) so the two sources match the same paper. The daily list is an *enrichment*: a failure is recorded in `Status()` for the Sources panel and never empties the arXiv list or fails the refresh. `RankPapers` already scored `HFUpvotes`+`Comments`, so the signal reaches the ranking without a new weight.
- **Scheduler:** `rpRefreshLoop` runs every 6 h with no jitter and no concurrency guard; the admin `POST /repopapers/refresh` runs the same refresh synchronously and returns `202` with `ok:false` when a source failed.
- **State and filters:** `saved`, `hidden`, `read` are stored per user; the API returns the whole list together with the state map, and the UI is what hides `hidden` items. **The server does not filter hidden items.** Topics come from the topic table and are matched against GitHub topics, keywords and languages for repos, and arXiv categories/keywords for papers.
- **UI:** `/repo-papers` — Repositories/Papers tabs, 7d/30d/90d/180d windows, topic selector, score pills, star-growth labels, save/hide, abstracts in a disclosure, "estimated" markers.
- **Not verified here:** live-network quality and rate-limit behaviour are untested in this environment (TD-008); the admin Sources page is still minimal.
