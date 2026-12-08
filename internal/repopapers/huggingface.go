package repopapers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Hugging Face Daily Papers (docs/modules/repo-papers.md §1): the community signal of a paper — upvotes and comments
// on the daily list. It is read once per refresh and blended into the papers the arXiv source returned, so a paper
// people are actually talking about ranks above an equally recent one nobody opened.

// HFSignal is one Daily Papers entry.
type HFSignal struct {
	ArxivID   string
	Title     string
	Abstract  string
	Upvotes   int
	Comments  int
	Published time.Time
	URL       string
}

// hfEntry is the wire shape. The API nests most fields under "paper" and repeats a few at the top level, and the
// comment counter has been renamed once, so the parser accepts every spelling it has seen.
type hfEntry struct {
	Paper struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Summary     string `json:"summary"`
		Published   string `json:"publishedAt"`
		Upvotes     int    `json:"upvotes"`
		Comments    int    `json:"numComments"`
		CommentsAlt int    `json:"comments"`
	} `json:"paper"`
	Title     string `json:"title"`
	Published string `json:"publishedAt"`
}

// Attention fetches today's list. A failure is recorded in Status() and returned; the caller keeps the arXiv list.
func (h *HTTP) Attention(ctx context.Context) ([]HFSignal, error) {
	u := h.base(h.HFURL, "https://huggingface.co/api/daily_papers") + "?limit=100"
	body, err := h.get(ctx, u, false)
	if err != nil {
		h.record("huggingface", err)
		return nil, err
	}
	signals, err := ParseHuggingFace(body)
	h.record("huggingface", err)
	return signals, err
}

// ParseHuggingFace reads the Daily Papers JSON. Entries without an arXiv id are dropped: they cannot be matched to a
// paper and would only add a link the rest of the module cannot use.
func ParseHuggingFace(raw []byte) ([]HFSignal, error) {
	var entries []hfEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("hugging face response: %w", err)
	}
	out := make([]HFSignal, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		id := normalizeArxivID(e.Paper.ID)
		if id == "" {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		s := HFSignal{ArxivID: id, Title: capText(strings.TrimSpace(e.Paper.Title), 300),
			Abstract: capText(strings.TrimSpace(e.Paper.Summary), 4000), Upvotes: e.Paper.Upvotes,
			Comments: maxInt(e.Paper.Comments, e.Paper.CommentsAlt), URL: "https://arxiv.org/abs/" + id}
		if s.Title == "" {
			s.Title = capText(strings.TrimSpace(e.Title), 300)
		}
		date := e.Paper.Published
		if date == "" {
			date = e.Published
		}
		if t, err := time.Parse(time.RFC3339, date); err == nil {
			s.Published = t
		}
		out = append(out, s)
	}
	return out, nil
}

// normalizeArxivID strips the URL form, the "arXiv:" prefix and the version suffix, so "2501.00001v2" and
// "https://arxiv.org/abs/2501.00001v1" both match the same paper.
func normalizeArxivID(id string) string {
	id = strings.TrimSpace(id)
	if i := strings.LastIndex(id, "/abs/"); i >= 0 {
		id = id[i+len("/abs/"):]
	}
	if i := strings.LastIndex(id, "/pdf/"); i >= 0 {
		id = id[i+len("/pdf/"):]
	}
	id = strings.TrimPrefix(id, "arXiv:")
	id = strings.TrimSuffix(id, ".pdf")
	if i := strings.LastIndex(id, "v"); i > 0 && allDigits(id[i+1:]) {
		id = id[:i]
	}
	return strings.TrimSpace(id)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// MergeAttention blends the Hugging Face signals into the papers: a paper already present gets the attention counts,
// and a paper only the daily list knows about is added as a preprint with the source that found it.
func MergeAttention(papers []Paper, signals []HFSignal) []Paper {
	if len(signals) == 0 {
		return papers
	}
	index := make(map[string]int, len(papers))
	for i, p := range papers {
		if key := paperKey(p); key != "" {
			index[key] = i
		}
	}
	for _, s := range signals {
		if i, ok := index[s.ArxivID]; ok {
			p := &papers[i]
			p.HFUpvotes = maxInt(p.HFUpvotes, s.Upvotes)
			p.Comments = maxInt(p.Comments, s.Comments)
			continue
		}
		u := s.URL
		if u == "" {
			u = "https://arxiv.org/abs/" + s.ArxivID
		}
		p := Paper{ID: "arXiv:" + s.ArxivID, Title: s.Title, Abstract: s.Abstract, Published: s.Published,
			Tier: 2, Source: "huggingface", URL: u, PDFURL: "https://arxiv.org/pdf/" + s.ArxivID,
			HFUpvotes: s.Upvotes, Comments: s.Comments}
		index[s.ArxivID] = len(papers)
		papers = append(papers, p)
	}
	return papers
}

func paperKey(p Paper) string {
	id := normalizeArxivID(p.ID)
	if id == "" {
		id = normalizeArxivID(p.URL)
	}
	// normalizeArxivID on an arbitrary URL keeps it as-is; only arXiv-shaped ids index a paper.
	if strings.ContainsAny(id, ": /") {
		return ""
	}
	return id
}
