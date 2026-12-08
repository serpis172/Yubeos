package repopapers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const hfFixture = `[
 {"paper": {"id": "2501.00001", "title": "Scaling retrieval-augmented generation", "summary": "RAG for local models.",
   "publishedAt": "2026-01-02T00:00:00.000Z", "upvotes": 210, "numComments": 18}},
 {"paper": {"id": "2501.00001v2", "title": "Scaling retrieval-augmented generation", "upvotes": 5}},
 {"paper": {"id": "https://arxiv.org/abs/2501.00009v1", "title": "A paper only the daily list found",
   "summary": "Only on HF.", "publishedAt": "2026-01-03T00:00:00.000Z", "upvotes": 33, "comments": 4}},
 {"paper": {"id": "", "title": "No arXiv id"}}
]`

func TestParseHuggingFace(t *testing.T) {
	signals, err := ParseHuggingFace([]byte(hfFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 2 { // the duplicate version and the entry without an id are dropped
		t.Fatalf("signals = %+v", signals)
	}
	first := signals[0]
	if first.ArxivID != "2501.00001" || first.Upvotes != 210 || first.Comments != 18 || first.Published.IsZero() {
		t.Fatalf("first = %+v", first)
	}
	if signals[1].ArxivID != "2501.00009" || signals[1].Comments != 4 || signals[1].URL != "https://arxiv.org/abs/2501.00009" {
		t.Fatalf("second = %+v", signals[1])
	}
	if _, err := ParseHuggingFace([]byte(`{"not": "a list"}`)); err == nil {
		t.Fatal("a wrong document was accepted")
	}
}

func TestNormalizeArxivID(t *testing.T) {
	cases := map[string]string{
		"2501.00001":                             "2501.00001",
		"2501.00001v2":                           "2501.00001",
		"arXiv:2501.00001":                       "2501.00001",
		"https://arxiv.org/abs/2501.00001v1":     "2501.00001",
		"https://arxiv.org/pdf/2501.00001v3":     "2501.00001",
		"https://arxiv.org/pdf/2501.00001v3.pdf": "2501.00001",
		"":                                       "",
	}
	for in, want := range cases {
		if got := normalizeArxivID(in); got != want {
			t.Fatalf("normalizeArxivID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMergeAttention(t *testing.T) {
	papers := []Paper{
		{ID: "http://arxiv.org/abs/2501.00001v1", Title: "From arXiv", Source: "arxiv", Tier: 2},
		{ID: "arXiv:2501.00002", Title: "Untouched", Source: "arxiv", Tier: 2, HFUpvotes: 9},
	}
	signals := []HFSignal{
		{ArxivID: "2501.00001", Upvotes: 210, Comments: 18},
		{ArxivID: "2501.00009", Title: "HF only", Abstract: "Only on the daily list.", Upvotes: 33},
		{ArxivID: "2501.00002", Upvotes: 3, Comments: 1}, // lower than what arXiv carried: never lowered
	}
	out := MergeAttention(papers, signals)
	if len(out) != 3 {
		t.Fatalf("merged = %+v", out)
	}
	if out[0].HFUpvotes != 210 || out[0].Comments != 18 || out[0].Source != "arxiv" {
		t.Fatalf("matched paper = %+v", out[0])
	}
	if out[1].HFUpvotes != 9 || out[1].Comments != 1 {
		t.Fatalf("existing signal was lowered: %+v", out[1])
	}
	if out[2].Source != "huggingface" || out[2].URL != "https://arxiv.org/abs/2501.00009" || out[2].Tier != 2 {
		t.Fatalf("added paper = %+v", out[2])
	}
	if len(MergeAttention(papers, nil)) != 2 {
		t.Fatal("an empty signal list changed the papers")
	}
}

func TestAttentionFetchesAndRecordsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		if r.URL.Query().Get("limit") == "" {
			t.Errorf("limit missing: %s", r.URL)
		}
		_, _ = w.Write([]byte(hfFixture))
	}))
	defer srv.Close()
	h := &HTTP{HFURL: srv.URL}
	signals, err := h.Attention(context.Background())
	if err != nil || len(signals) != 2 {
		t.Fatalf("attention = %v, %v", signals, err)
	}
	var seen bool
	for _, st := range h.Status() {
		if st.Name == "huggingface" {
			seen = true
			if st.LastFetch.IsZero() || st.LastError != "" {
				t.Fatalf("status = %+v", st)
			}
		}
	}
	if !seen {
		t.Fatal("huggingface is missing from Status()")
	}

	failing := &HTTP{HFURL: srv.URL + "/broken"}
	if _, err := failing.Attention(context.Background()); err == nil {
		t.Fatal("a failing source returned no error")
	}
	var found bool
	for _, st := range failing.Status() {
		if st.Name == "huggingface" && st.LastError != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("the failure was not recorded in Status()")
	}
}

// TestRefreshBlendsAttentionInService proves the merge happens in the refresh, not just in the helper.
func TestRefreshBlendsAttentionInService(t *testing.T) {
	svc := &Service{Store: NewMem(), Src: Demo{}}
	if err := svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	papers, _, err := svc.Papers(context.Background(), "7d", "", "hot")
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range papers {
		if p.ID == "arXiv:2601.00009" && p.Source == "huggingface" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the daily-paper entry is missing: %+v", papers)
	}
}
