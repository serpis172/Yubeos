package repopapers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SourceStatus is what the Sources page shows.
type SourceStatus struct {
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	LastFetch time.Time `json:"lastFetch,omitempty"`
	LastError string    `json:"lastError,omitempty"`
}

// Sources fetches candidates. Failures of one source must not remove the others (the caller keeps the cache).
type Sources interface {
	Repos(ctx context.Context, topics []Topic) ([]Repo, error)
	Papers(ctx context.Context, topics []Topic) ([]Paper, error)
	// Attention is the Hugging Face Daily Papers signal; it enriches Papers and never replaces it.
	Attention(ctx context.Context) ([]HFSignal, error)
	Status() []SourceStatus
}

// HTTP is the live sources client: GitHub Search, arXiv Atom and Hugging Face Daily Papers.
type HTTP struct {
	Client    *http.Client
	GitHubURL string // default https://api.github.com
	ArxivURL  string // default https://export.arxiv.org/api/query
	HFURL     string // default https://huggingface.co/api/daily_papers
	Token     string // optional GitHub PAT

	mu        sync.Mutex
	last      map[string]time.Time // last completed fetch per source (shown in Status)
	lastErr   map[string]string
	arxivNext time.Time // earliest start of the next arXiv request (see throttle)
}

func (h *HTTP) client() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (h *HTTP) base(override, def string) string {
	if override != "" {
		return override
	}
	return def
}

// throttle enforces the arXiv policy (one request every 3 s). Each caller reserves the next free slot, so
// concurrent callers queue up instead of bursting. Its state is separate from last/lastErr, which only report
// what Status shows.
func (h *HTTP) throttle(ctx context.Context, gap time.Duration) error {
	h.mu.Lock()
	start := time.Now()
	if h.arxivNext.After(start) {
		start = h.arxivNext
	}
	h.arxivNext = start.Add(gap)
	h.mu.Unlock()
	if wait := time.Until(start); wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (h *HTTP) record(name string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		h.last = map[string]time.Time{}
	}
	if h.lastErr == nil {
		h.lastErr = map[string]string{}
	}
	h.last[name] = time.Now()
	if err != nil {
		h.lastErr[name] = err.Error()
	} else {
		delete(h.lastErr, name)
	}
}

// Repos searches GitHub for the topic queries, capped per topic.
func (h *HTTP) Repos(ctx context.Context, topics []Topic) ([]Repo, error) {
	seen := map[string]bool{}
	out := []Repo{}
	var lastErr error
	for _, t := range topics {
		q := githubQuery(t)
		if q == "" {
			continue
		}
		u := h.base(h.GitHubURL, "https://api.github.com") + "/search/repositories?sort=stars&order=desc&per_page=30&q=" + urlQueryEscape(q)
		body, err := h.get(ctx, u, true)
		if err != nil {
			lastErr = err
			continue
		}
		repos, err := ParseGitHubSearch(body)
		if err != nil {
			lastErr = err
			continue
		}
		for _, r := range repos {
			if !seen[r.ID] {
				seen[r.ID] = true
				out = append(out, r)
			}
		}
	}
	h.record("github", lastErr)
	return out, lastErr
}

func githubQuery(t Topic) string {
	parts := []string{}
	if len(t.GitHubTopics) > 0 {
		parts = append(parts, "topic:"+t.GitHubTopics[0])
	}
	for _, kw := range t.Keywords {
		parts = append(parts, kw)
		break
	}
	for _, l := range t.Languages {
		parts = append(parts, "language:"+l)
		break
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ")
}

func (h *HTTP) get(ctx context.Context, url string, github bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "yubeos (+https://github.com/serpis172/Yubeos)")
	req.Header.Set("Accept", "application/json")
	if github && h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	res, err := h.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%s: rate limited (retry after %s)", url, res.Header.Get("Retry-After"))
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 5<<20))
}

type ghSearch struct {
	Items []struct {
		ID          int64    `json:"id"`
		FullName    string   `json:"full_name"`
		Description string   `json:"description"`
		Language    string   `json:"language"`
		Topics      []string `json:"topics"`
		Stars       int      `json:"stargazers_count"`
		Forks       int      `json:"forks_count"`
		Archived    bool     `json:"archived"`
		Fork        bool     `json:"fork"`
		PushedAt    string   `json:"pushed_at"`
		HTMLURL     string   `json:"html_url"`
		License     *struct {
			SPDX string `json:"spdx_id"`
		} `json:"license"`
	} `json:"items"`
}

// ParseGitHubSearch reads the Search API response.
func ParseGitHubSearch(raw []byte) ([]Repo, error) {
	var in ghSearch
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("github response: %w", err)
	}
	out := make([]Repo, 0, len(in.Items))
	for _, it := range in.Items {
		r := Repo{ID: fmt.Sprint(it.ID), Name: it.FullName, Description: capText(it.Description, 400), Language: it.Language,
			Topics: it.Topics, Stars: it.Stars, Forks: it.Forks, Archived: it.Archived, Fork: it.Fork, URL: it.HTMLURL}
		if it.License != nil {
			r.License = it.License.SPDX
		}
		if t, err := time.Parse(time.RFC3339, it.PushedAt); err == nil {
			r.PushedAt = t
		}
		out = append(out, r)
	}
	return out, nil
}

// Papers fetches arXiv entries for the topic categories.
func (h *HTTP) Papers(ctx context.Context, topics []Topic) ([]Paper, error) {
	cats := map[string]bool{}
	for _, t := range topics {
		for _, c := range t.ArxivCategories {
			cats[c] = true
		}
	}
	if len(cats) == 0 {
		cats["cs.LG"] = true
	}
	query := make([]string, 0, len(cats))
	for c := range cats {
		query = append(query, "cat:"+c)
	}
	u := h.base(h.ArxivURL, "https://export.arxiv.org/api/query") + "?search_query=" + urlQueryEscape(strings.Join(query, "+OR+")) + "&sortBy=submittedDate&sortOrder=descending&max_results=100"
	if err := h.throttle(ctx, 3*time.Second); err != nil {
		return nil, err
	}
	body, err := h.get(ctx, u, false)
	if err != nil {
		h.record("arxiv", err)
		return nil, err
	}
	papers, err := ParseArxiv(body)
	h.record("arxiv", err)
	return papers, err
}

type atomFeed struct {
	Entries []struct {
		ID      string `xml:"id"`
		Title   string `xml:"title"`
		Summary string `xml:"summary"`
		Link    []struct {
			Href string `xml:"href,attr"`
			Type string `xml:"type,attr"`
		} `xml:"link"`
		Authors []struct {
			Name string `xml:"name"`
		} `xml:"author"`
		Published string `xml:"published"`
	} `xml:"entry"`
}

// ParseArxiv reads the arXiv Atom feed and classifies preprints as tier 2.
func ParseArxiv(raw []byte) ([]Paper, error) {
	var feed atomFeed
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, fmt.Errorf("arxiv response: %w", err)
	}
	out := make([]Paper, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		p := Paper{ID: e.ID, Title: capText(strings.TrimSpace(e.Title), 300), Abstract: capText(strings.TrimSpace(e.Summary), 4000),
			Tier: 2, Source: "arxiv", URL: e.ID}
		for _, a := range e.Authors {
			p.Authors = append(p.Authors, a.Name)
		}
		for _, l := range e.Link {
			if l.Type == "application/pdf" {
				p.PDFURL = l.Href
			}
		}
		if t, err := time.Parse(time.RFC3339, e.Published); err == nil {
			p.Published = t
		}
		out = append(out, p)
	}
	return out, nil
}

// Status reports per-source freshness.
func (h *HTTP) Status() []SourceStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []SourceStatus{}
	for _, name := range []string{"github", "arxiv", "huggingface"} {
		out = append(out, SourceStatus{Name: name, Enabled: true, LastFetch: h.last[name], LastError: h.lastErr[name]})
	}
	return out
}

func capText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func urlQueryEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, " ", "+"), "/", "%2F"), ":", "%3A")
}

// Demo returns deterministic fixtures so the module works without network access.
type Demo struct{}

func (Demo) Repos(context.Context, []Topic) ([]Repo, error) {
	now := time.Now()
	mk := func(id, name, desc, lang string, topics []string, stars, start, forks int, pushed time.Duration) Repo {
		return Repo{ID: id, Name: name, Description: desc, Language: lang, Topics: topics, Stars: stars, StarsAtStart: start,
			DeltaStars: stars - start, Forks: forks, License: "MIT", PushedAt: now.Add(-pushed), URL: "https://github.com/" + name}
	}
	return []Repo{
		mk("1", "acme/llm-runner", "Run LLMs locally with one command", "Go", []string{"llm", "self-hosted"}, 4200, 900, 320, 2*time.Hour),
		mk("2", "acme/zfs-tools", "ZFS snapshots and replication tools", "Rust", []string{"zfs", "nas"}, 1800, 1500, 140, 26*time.Hour),
		mk("3", "acme/homelab-dash", "Dashboard for the homelab", "TypeScript", []string{"homelab", "self-hosted"}, 950, 300, 88, 5*time.Hour),
		mk("4", "acme/embedded-os", "Small operating system for appliances", "C", []string{"operating-system"}, 6400, 6300, 900, 72*time.Hour),
		mk("5", "acme/old-project", "Archived experiment", "Go", []string{"golang"}, 1200, 1180, 40, 400*24*time.Hour),
	}, nil
}

func (Demo) Papers(context.Context, []Topic) ([]Paper, error) {
	now := time.Now()
	return []Paper{
		{ID: "arXiv:2601.00001", Title: "Scaling retrieval-augmented generation for local models", Tier: 2, Source: "arxiv",
			Published: now.Add(-3 * 24 * time.Hour), HFUpvotes: 210, Comments: 18, Citations: 4, CitationVelocity: 2.1,
			URL: "https://arxiv.org/abs/2601.00001", Abstract: "We study RAG pipelines for small local models."},
		{ID: "arXiv:2601.00002", Title: "A filesystem for append-only NVMe arrays", Tier: 2, Source: "arxiv",
			Published: now.Add(-11 * 24 * time.Hour), HFUpvotes: 64, Comments: 5, Citations: 1, CitationVelocity: 0.4,
			URL: "https://arxiv.org/abs/2601.00002", Abstract: "Design of an append-only filesystem for NVMe."},
		{ID: "arXiv:2601.00003", Title: "Scheduling heterogeneous storage classes", Venue: "USENIX FAST", Tier: 1, Source: "arxiv",
			Published: now.Add(-40 * 24 * time.Hour), HFUpvotes: 40, Comments: 2, Citations: 22, CitationVelocity: 1.7,
			URL: "https://arxiv.org/abs/2601.00003", Abstract: "Peer-reviewed scheduling for mixed HDD/SSD pools.",
			GitHubStars: 340, CodeURL: "https://github.com/acme/zfs-tools"},
	}, nil
}

// Attention returns the same signals the demo papers already carry, so the merge is exercised without network access.
func (Demo) Attention(context.Context) ([]HFSignal, error) {
	return []HFSignal{
		{ArxivID: "2601.00001", Upvotes: 210, Comments: 18, URL: "https://arxiv.org/abs/2601.00001"},
		{ArxivID: "2601.00009", Title: "Daily-paper entry without an arXiv match", Upvotes: 33, Comments: 4,
			URL: "https://arxiv.org/abs/2601.00009"},
	}, nil
}

func (Demo) Status() []SourceStatus {
	return []SourceStatus{{Name: "demo", Enabled: true, LastFetch: time.Now()}}
}
