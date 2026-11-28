// Package repopapers implements the Repo-Papers module (docs/modules/repo-papers.md, Phase 8): deterministic
// ranking over cached snapshots, pluggable sources, per-user saved/hidden state.
package repopapers

import (
	"math"
	"sort"
	"strings"
	"time"
)

// Repo is one GitHub repository with its in-window star delta.
type Repo struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	Language     string             `json:"language,omitempty"`
	Topics       []string           `json:"topics,omitempty"`
	Stars        int                `json:"stars"`
	StarsAtStart int                `json:"starsAtStart"`
	DeltaStars   int                `json:"deltaStars"`
	Forks        int                `json:"forks"`
	License      string             `json:"license,omitempty"`
	PushedAt     time.Time          `json:"pushedAt"`
	URL          string             `json:"url"`
	Archived     bool               `json:"archived,omitempty"`
	Fork         bool               `json:"fork,omitempty"`
	Score        float64            `json:"score"`
	Breakdown    map[string]float64 `json:"breakdown,omitempty"`
	// Estimated is true when no snapshot covers the whole window (cold start).
	Estimated bool `json:"estimated,omitempty"`
}

// Paper is one paper with its attention and citation signals.
type Paper struct {
	ID               string             `json:"id"`
	Title            string             `json:"title"`
	Abstract         string             `json:"abstract"`
	Authors          []string           `json:"authors,omitempty"`
	Venue            string             `json:"venue,omitempty"`
	Published        time.Time          `json:"published"`
	Tier             int                `json:"tier"`   // 1 peer-reviewed allow-list, 2 preprint, 3 other
	Source           string             `json:"source"` // arxiv | semantic-scholar | openalex
	Citations        int                `json:"citations"`
	CitationVelocity float64            `json:"citationVelocity"`
	HFUpvotes        int                `json:"hfUpvotes"`
	Comments         int                `json:"comments"`
	GitHubStars      int                `json:"githubStars"`
	URL              string             `json:"url"`
	PDFURL           string             `json:"pdfUrl,omitempty"`
	CodeURL          string             `json:"codeUrl,omitempty"`
	Score            float64            `json:"score"`
	Breakdown        map[string]float64 `json:"breakdown,omitempty"`
}

// Weights are configurable in repopapers.ranking.*; the defaults are the documented ones.
type Weights struct {
	DeltaStars   float64 `json:"deltaStars"`
	Growth       float64 `json:"growth"`
	Forks        float64 `json:"forks"`
	Recency      float64 `json:"recency"`
	Attention    float64 `json:"attention"`
	Velocity     float64 `json:"velocity"`
	Tier         float64 `json:"tier"`
	CodeRepo     float64 `json:"codeRepo"`
	PaperRecency float64 `json:"paperRecency"`
}

// DefaultWeights returns the documented defaults.
func DefaultWeights() Weights {
	return Weights{DeltaStars: 0.55, Growth: 0.25, Forks: 0.10, Recency: 0.10,
		Attention: 0.35, Velocity: 0.30, Tier: 0.15, CodeRepo: 0.10, PaperRecency: 0.10}
}

// Windows supported by the UI.
var Windows = map[string]time.Duration{"7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour,
	"90d": 90 * 24 * time.Hour, "180d": 180 * 24 * time.Hour}

// Topic is a saved query (docs/modules/repo-papers.md §3).
type Topic struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	GitHubTopics    []string `json:"githubTopics"`
	Keywords        []string `json:"keywords"`
	Languages       []string `json:"languages"`
	ArxivCategories []string `json:"arxivCategories"`
	MinStars        int      `json:"minStars"`
	Builtin         bool     `json:"builtin,omitempty"`
}

// MatchesRepo applies the deterministic matcher.
func (t Topic) MatchesRepo(r Repo) bool {
	if r.Stars < t.MinStars {
		return false
	}
	for _, want := range t.GitHubTopics {
		for _, have := range r.Topics {
			if strings.EqualFold(want, have) {
				return true
			}
		}
	}
	hay := strings.ToLower(r.Name + " " + r.Description + " " + strings.Join(r.Topics, " "))
	for _, kw := range t.Keywords {
		if kw != "" && containsWord(hay, strings.ToLower(kw)) {
			return true
		}
	}
	for _, lang := range t.Languages {
		if r.Language != "" && strings.EqualFold(lang, r.Language) {
			return true
		}
	}
	return len(t.GitHubTopics) == 0 && len(t.Keywords) == 0 && len(t.Languages) == 0
}

// MatchesPaper applies the paper matcher (category or keyword in title/abstract).
func (t Topic) MatchesPaper(p Paper) bool {
	for _, cat := range t.ArxivCategories {
		if strings.EqualFold(cat, p.Source) || strings.HasPrefix(strings.ToLower(p.ID), strings.ToLower(cat)+":") {
			return true
		}
	}
	hay := strings.ToLower(p.Title + " " + p.Abstract)
	for _, kw := range t.Keywords {
		if kw != "" && containsWord(hay, strings.ToLower(kw)) {
			return true
		}
	}
	return len(t.ArxivCategories) == 0 && len(t.Keywords) == 0
}

func containsWord(hay, needle string) bool {
	idx := 0
	for {
		i := strings.Index(hay[idx:], needle)
		if i < 0 {
			return false
		}
		start := idx + i
		end := start + len(needle)
		beforeOK := start == 0 || !isWordByte(hay[start-1])
		afterOK := end == len(hay) || !isWordByte(hay[end])
		if beforeOK && afterOK {
			return true
		}
		idx = start + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}

// RankRepos filters and scores repositories for a window. It returns a new slice sorted by score.
func RankRepos(in []Repo, window time.Duration, now time.Time, w Weights) []Repo {
	if window <= 0 {
		window = 7 * 24 * time.Hour
	}
	out := make([]Repo, 0, len(in))
	for _, r := range in {
		if r.Archived || r.Fork || r.Stars < 50 {
			continue
		}
		if !r.PushedAt.IsZero() && now.Sub(r.PushedAt) > 2*window {
			continue
		}
		if spammy(r) {
			continue
		}
		if r.StarsAtStart == 0 && r.DeltaStars == 0 {
			r.Estimated = true
			// Cold start: no snapshot history. Fall back to absolute stars scaled down, never claiming growth.
			r.Breakdown = map[string]float64{"coldStart": 1}
			r.Score = 0
			out = append(out, r)
			continue
		}
		if r.DeltaStars == 0 {
			r.DeltaStars = r.Stars - r.StarsAtStart
		}
		out = append(out, r)
	}

	deltas := make([]float64, 0, len(out))
	growths := make([]float64, 0, len(out))
	forks := make([]float64, 0, len(out))
	recency := make([]float64, 0, len(out))
	for _, r := range out {
		if r.Estimated {
			continue
		}
		deltas = append(deltas, math.Log1p(float64(maxInt(r.DeltaStars, 0))))
		base := r.StarsAtStart
		if base < 50 {
			base = 50
		}
		growths = append(growths, float64(maxInt(r.DeltaStars, 0))/float64(base))
		forks = append(forks, math.Log1p(float64(maxInt(r.Forks, 0))))
		recency = append(recency, recencyScore(r.PushedAt, now, window))
	}
	rankDelta, rankGrowth, rankForks := percentiles(deltas), percentiles(growths), percentiles(forks)
	rankRecency := percentiles(recency)
	di, gi, fi, ri := 0, 0, 0, 0
	for i := range out {
		r := &out[i]
		if r.Estimated {
			continue
		}
		bd := map[string]float64{
			"deltaStars": rankDelta[di], "growth": rankGrowth[gi], "forks": rankForks[fi], "recency": rankRecency[ri],
		}
		di, gi, fi, ri = di+1, gi+1, fi+1, ri+1
		r.Breakdown = bd
		r.Score = w.DeltaStars*bd["deltaStars"] + w.Growth*bd["growth"] + w.Forks*bd["forks"] + w.Recency*bd["recency"]
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Estimated != out[j].Estimated {
			return !out[i].Estimated
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Stars > out[j].Stars
	})
	return out
}

// SortRepos applies the requested order: trending (score), stars or new.
func SortRepos(list []Repo, order string) {
	switch order {
	case "stars":
		sort.SliceStable(list, func(i, j int) bool { return list[i].Stars > list[j].Stars })
	case "new":
		sort.SliceStable(list, func(i, j int) bool { return list[i].PushedAt.After(list[j].PushedAt) })
	}
}

func spammy(r Repo) bool {
	if r.Stars > 1000 && r.Forks == 0 && r.StarsAtStart == 0 && r.DeltaStars >= 1000 {
		return true // implausible one-shot spike
	}
	name := strings.ToLower(r.Name)
	return strings.Contains(name, "awesome-") && r.StarsAtStart == 0 && r.DeltaStars > 500
}

func recencyScore(t, now time.Time, window time.Duration) float64 {
	if t.IsZero() {
		return 0
	}
	age := now.Sub(t)
	if age < 0 {
		age = 0
	}
	return math.Exp(-float64(age) / float64(window))
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// percentiles maps values to their rank percentile in [0,1] (ties share the average rank).
func percentiles(values []float64) []float64 {
	n := len(values)
	if n == 0 {
		return nil
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return values[idx[a]] < values[idx[b]] })
	out := make([]float64, n)
	if n == 1 {
		out[idx[0]] = 1
		return out
	}
	for rank, i := range idx {
		out[i] = float64(rank) / float64(n-1)
	}
	return out
}

// RankPapers scores papers for a window. Short windows renormalise the weights toward attention and recency because
// citations are too sparse to rank (docs/modules/repo-papers.md §4).
func RankPapers(in []Paper, window time.Duration, now time.Time, w Weights) []Paper {
	if window <= 0 {
		window = 7 * 24 * time.Hour
	}
	if window <= 30*24*time.Hour {
		sum := w.Attention + w.PaperRecency
		other := w.Velocity + w.Tier + w.CodeRepo
		w.Attention += other * (w.Attention / maxF(sum, 0.001)) * 0.5
		w.Velocity *= 0.5
		w.CodeRepo *= 0.5
		w.PaperRecency += 0.05
	}
	attention := make([]float64, 0, len(in))
	velocity := make([]float64, 0, len(in))
	code := make([]float64, 0, len(in))
	recency := make([]float64, 0, len(in))
	for _, p := range in {
		attention = append(attention, math.Log1p(float64(maxInt(p.HFUpvotes, 0)+p.Comments)))
		velocity = append(velocity, math.Log1p(p.CitationVelocity))
		code = append(code, math.Log1p(float64(maxInt(p.GitHubStars, 0))))
		recency = append(recency, math.Exp(-now.Sub(p.Published).Hours()/24.0/21.0))
	}
	rA, rV, rC, rR := percentiles(attention), percentiles(velocity), percentiles(code), percentiles(recency)
	out := make([]Paper, len(in))
	copy(out, in)
	for i := range out {
		p := &out[i]
		tier := 0.0
		switch p.Tier {
		case 1:
			tier = 1
		case 2:
			tier = 0.5
		}
		bd := map[string]float64{"attention": rA[i], "velocity": rV[i], "tier": tier, "codeRepo": rC[i], "recency": rR[i]}
		p.Breakdown = bd
		p.Score = w.Attention*bd["attention"] + w.Velocity*bd["velocity"] + w.Tier*bd["tier"] +
			w.CodeRepo*bd["codeRepo"] + w.PaperRecency*bd["recency"]
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].HFUpvotes > out[j].HFUpvotes
	})
	return out
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// SortPapers applies the requested order.
func SortPapers(list []Paper, order string) {
	switch order {
	case "cited":
		sort.SliceStable(list, func(i, j int) bool { return list[i].Citations > list[j].Citations })
	case "new":
		sort.SliceStable(list, func(i, j int) bool { return list[i].Published.After(list[j].Published) })
	}
}

// BuiltinTopics are editable but present on a fresh install.
func BuiltinTopics() []Topic {
	return []Topic{
		{ID: "ai-ml", Name: "AI/ML", GitHubTopics: []string{"machine-learning", "deep-learning", "artificial-intelligence"},
			Keywords: []string{"llm", "transformer", "diffusion"}, ArxivCategories: []string{"cs.LG", "cs.AI"}, MinStars: 50, Builtin: true},
		{ID: "llm-tooling", Name: "LLM tooling", GitHubTopics: []string{"llm", "llm-inference", "rag"},
			Keywords: []string{"prompt", "embedding", "agent"}, ArxivCategories: []string{"cs.CL"}, MinStars: 50, Builtin: true},
		{ID: "self-hosting", Name: "Self-hosting", GitHubTopics: []string{"self-hosted", "homelab", "docker"},
			Keywords: []string{"nas", "selfhosted"}, ArxivCategories: []string{"cs.DC"}, MinStars: 50, Builtin: true},
		{ID: "homelab-nas", Name: "Homelab/NAS", GitHubTopics: []string{"nas", "zfs", "homelab"},
			Keywords: []string{"storage", "backup"}, ArxivCategories: []string{"cs.DC"}, MinStars: 50, Builtin: true},
		{ID: "rust", Name: "Rust", Languages: []string{"Rust"}, Keywords: []string{"rust"}, MinStars: 50, Builtin: true},
		{ID: "go", Name: "Go", Languages: []string{"Go"}, Keywords: []string{"golang"}, MinStars: 50, Builtin: true},
		{ID: "devops", Name: "DevOps", GitHubTopics: []string{"devops", "kubernetes", "infrastructure"},
			Keywords: []string{"terraform", "ci"}, MinStars: 50, Builtin: true},
		{ID: "security", Name: "Security", GitHubTopics: []string{"security", "cybersecurity"},
			Keywords: []string{"vulnerability", "cve"}, ArxivCategories: []string{"cs.CR"}, MinStars: 50, Builtin: true},
		{ID: "data-eng", Name: "Data engineering", GitHubTopics: []string{"data-engineering", "etl", "data-pipeline"},
			Keywords: []string{"airflow", "dbt"}, ArxivCategories: []string{"cs.DB"}, MinStars: 50, Builtin: true},
		{ID: "systems", Name: "Systems", GitHubTopics: []string{"operating-system", "kernel"},
			Keywords: []string{"filesystem", "scheduler"}, ArxivCategories: []string{"cs.OS", "cs.DC"}, MinStars: 50, Builtin: true},
	}
}
