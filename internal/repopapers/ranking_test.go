package repopapers

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestRankReposOrdersByGrowth(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	repos := []Repo{
		{ID: "a", Name: "a", Stars: 10_000, StarsAtStart: 9_999, Forks: 500, PushedAt: now.Add(-24 * time.Hour)},
		{ID: "b", Name: "b", Stars: 2_000, StarsAtStart: 1_000, Forks: 300, PushedAt: now.Add(-2 * time.Hour)},
		{ID: "c", Name: "c", Stars: 5_000, StarsAtStart: 5_000, Forks: 100, PushedAt: now.Add(-48 * time.Hour)},
	}
	out := RankRepos(repos, 7*24*time.Hour, now, DefaultWeights())
	if len(out) != 3 {
		t.Fatalf("out = %d", len(out))
	}
	if out[0].ID != "b" {
		t.Fatalf("fastest grower is not first: %+v", out)
	}
	for _, r := range out {
		if r.Score < 0 || r.Score > 1.0001 {
			t.Fatalf("score out of range: %+v", r)
		}
		if len(r.Breakdown) == 0 {
			t.Fatalf("missing breakdown: %+v", r)
		}
	}
}

func TestRankReposFilters(t *testing.T) {
	now := time.Now()
	repos := []Repo{
		{ID: "ok", Stars: 100, StarsAtStart: 90, PushedAt: now},
		{ID: "archived", Stars: 1000, StarsAtStart: 1, Archived: true, PushedAt: now},
		{ID: "fork", Stars: 1000, StarsAtStart: 1, Fork: true, PushedAt: now},
		{ID: "tiny", Stars: 10, StarsAtStart: 1, PushedAt: now},
		{ID: "stale", Stars: 1000, StarsAtStart: 1, PushedAt: now.Add(-30 * 24 * time.Hour)},
		{ID: "spike", Stars: 5000, StarsAtStart: 0, DeltaStars: 5000, Forks: 0, PushedAt: now},
		{ID: "awesome-list", Name: "awesome-lists", Stars: 3000, StarsAtStart: 0, DeltaStars: 3000, PushedAt: now},
	}
	out := RankRepos(repos, 7*24*time.Hour, now, DefaultWeights())
	for _, r := range out {
		switch r.ID {
		case "ok", "old-honest":
		default:
			t.Fatalf("filtered item %q survived: %+v", r.ID, out)
		}
	}
	if len(out) != 1 {
		t.Fatalf("out = %+v", out)
	}
}

func TestColdStartIsLabelled(t *testing.T) {
	now := time.Now()
	out := RankRepos([]Repo{{ID: "new", Stars: 500, Forks: 10, PushedAt: now}}, 7*24*time.Hour, now, DefaultWeights())
	if len(out) != 1 || !out[0].Estimated {
		t.Fatalf("cold start not labelled: %+v", out)
	}
	if out[0].Score != 0 {
		t.Fatalf("cold start should not claim a trend score: %+v", out[0])
	}
}

func TestRankPapersShortWindowReweights(t *testing.T) {
	now := time.Now()
	papers := []Paper{
		{ID: "hot", HFUpvotes: 200, Published: now.Add(-2 * 24 * time.Hour), Tier: 2, Citations: 1},
		{ID: "cited", HFUpvotes: 2, Published: now.Add(-300 * 24 * time.Hour), Tier: 1, Citations: 900, CitationVelocity: 9},
	}
	short := RankPapers(papers, 7*24*time.Hour, now, DefaultWeights())
	if short[0].ID != "hot" {
		t.Fatalf("short window should favour attention: %+v", short)
	}
	long := RankPapers(papers, 180*24*time.Hour, now, DefaultWeights())
	if long[0].Breakdown == nil || long[0].Breakdown["tier"] < 0 {
		t.Fatalf("breakdown = %+v", long[0].Breakdown)
	}
	for _, p := range long {
		if math.IsNaN(p.Score) {
			t.Fatalf("NaN score: %+v", p)
		}
	}
}

func TestTopicMatching(t *testing.T) {
	topic := Topic{ID: "t", Keywords: []string{"zfs"}, Languages: []string{"Go"}, MinStars: 50}
	if !topic.MatchesRepo(Repo{Stars: 100, Language: "Rust", Description: "ZFS tools"}) {
		t.Fatal("keyword not matched")
	}
	if !topic.MatchesRepo(Repo{Stars: 100, Language: "Go"}) {
		t.Fatal("language not matched")
	}
	if topic.MatchesRepo(Repo{Stars: 100, Description: "contains zfsbutnotaword"}) {
		t.Fatal("word-boundary matcher failed")
	}
	if topic.MatchesRepo(Repo{Stars: 10, Language: "Go"}) {
		t.Fatal("minStars ignored")
	}
}

func TestServiceOfflineAndCache(t *testing.T) {
	ctx := context.Background()
	mem := NewMem()
	svc := &Service{Store: mem, Src: Demo{}}
	// Offline before the first refresh: empty list, no error.
	repos, _, err := svc.Repos(ctx, "7d", "", "trending")
	if err != nil || len(repos) != 0 {
		t.Fatalf("empty cache = %+v, %v", repos, err)
	}
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	repos, at, err := svc.Repos(ctx, "7d", "self-hosting", "")
	if err != nil || at.IsZero() || len(repos) == 0 {
		t.Fatalf("repos after refresh = %+v, %v, %v", repos, at, err)
	}
	// Second refresh creates a later snapshot; the delta gets smaller, never negative.
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	repos, _, _ = svc.Repos(ctx, "7d", "", "")
	for _, r := range repos {
		if r.DeltaStars < 0 {
			t.Fatalf("negative delta: %+v", r)
		}
	}
	papers, _, err := svc.Papers(ctx, "30d", "", "hot")
	if err != nil || len(papers) == 0 {
		t.Fatalf("papers = %+v, %v", papers, err)
	}
	if _, _, err := svc.Repos(ctx, "5y", "", ""); err == nil {
		t.Fatal("invalid window accepted")
	}
}

func TestServiceTopicsAndState(t *testing.T) {
	ctx := context.Background()
	svc := &Service{Store: NewMem(), Src: Demo{}}
	topics, err := svc.Topics(ctx)
	if err != nil || len(topics) == 0 {
		t.Fatalf("builtin topics = %d, %v", len(topics), err)
	}
	if _, err := svc.PutTopic(ctx, Topic{ID: "Bad ID", Name: "x"}); err == nil {
		t.Fatal("invalid topic id accepted")
	}
	custom, err := svc.PutTopic(ctx, Topic{ID: "my-topic", Name: "Mine", Keywords: []string{"zfs"}, MinStars: 10})
	if err != nil || custom.ID != "my-topic" {
		t.Fatalf("put topic = %+v, %v", custom, err)
	}
	if err := svc.DeleteTopic(ctx, "my-topic"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteTopic(ctx, "my-topic"); err == nil {
		t.Fatal("deleting a missing topic succeeded")
	}
	if err := svc.SetState(ctx, "alice", "repo:1", "saved"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetState(ctx, "alice", "repo:1", "bogus"); err == nil {
		t.Fatal("invalid state accepted")
	}
	if state, _ := svc.State(ctx, "alice"); state["repo:1"] != "saved" {
		t.Fatalf("state = %v", state)
	}
	if other, _ := svc.State(ctx, "bob"); len(other) != 0 {
		t.Fatal("state leaked between users")
	}
}

func TestParseGitHubAndArxiv(t *testing.T) {
	repos, err := ParseGitHubSearch([]byte(`{"items":[{"id":1,"full_name":"a/b","description":"d","language":"Go","topics":["zfs"],"stargazers_count":100,"forks_count":5,"pushed_at":"2026-11-27T10:00:00Z","html_url":"https://github.com/a/b"}]}`))
	if err != nil || len(repos) != 1 || repos[0].Stars != 100 || repos[0].PushedAt.IsZero() {
		t.Fatalf("github = %+v, %v", repos, err)
	}
	if _, err := ParseGitHubSearch([]byte("nope")); err == nil {
		t.Fatal("invalid github JSON accepted")
	}
	atom := `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><entry><id>http://arxiv.org/abs/2601.00001v1</id><title>T</title><summary>S</summary><published>2026-11-01T00:00:00Z</published><author><name>A</name></author><link href="http://arxiv.org/pdf/2601.00001" type="application/pdf"/></entry></feed>`
	papers, err := ParseArxiv([]byte(atom))
	if err != nil || len(papers) != 1 || papers[0].PDFURL == "" || papers[0].Tier != 2 {
		t.Fatalf("arxiv = %+v, %v", papers, err)
	}
	if _, err := ParseArxiv([]byte("nope")); err == nil {
		t.Fatal("invalid atom accepted")
	}
}
