package repopapers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Service ranks cached items for the UI and refreshes them from the sources.
type Service struct {
	Store   Store
	Src     Sources
	Weights Weights
	Now     func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) weights() Weights {
	if s.Weights == (Weights{}) {
		return DefaultWeights()
	}
	return s.Weights
}

// Refresh fetches new candidates and stores them (plus a star snapshot) in the cache. A total failure leaves the
// previous cache untouched, which is what makes offline use work.
func (s *Service) Refresh(ctx context.Context) error {
	if s.Store == nil || s.Src == nil {
		return errors.New("repopapers: not configured")
	}
	topics, err := s.Topics(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	states := s.sourceStates(ctx)
	var firstErr error
	var repos []Repo
	var rerr error
	if sourceEnabled(states, "github") {
		repos, rerr = s.Src.Repos(ctx, topics)
		if rerr != nil {
			firstErr = rerr
		}
	}
	if rerr == nil && sourceEnabled(states, "github") {
		data, _ := json.Marshal(repos)
		if err := s.Store.PutCache(ctx, "repos", data, now); err != nil {
			return err
		}
		if err := s.Store.PutSnapshots(ctx, repos, now); err != nil {
			return err
		}
	}
	var papers []Paper
	var perr error
	if sourceEnabled(states, "arxiv") {
		papers, perr = s.Src.Papers(ctx, topics)
		if perr != nil && firstErr == nil {
			firstErr = perr
		}
	}
	// Hugging Face enriches the list; a failure there is reported by Status() and never emptied the papers.
	if sourceEnabled(states, "huggingface") {
		if att, aerr := s.Src.Attention(ctx); aerr == nil && len(papers) > 0 {
			papers = MergeAttention(papers, att)
		}
	}
	if perr == nil && sourceEnabled(states, "arxiv") {
		data, _ := json.Marshal(papers)
		if err := s.Store.PutCache(ctx, "papers", data, now); err != nil {
			return err
		}
	}
	return firstErr
}

// Repos returns the ranked list for a window and topic.
func (s *Service) Repos(ctx context.Context, window, topicID, order string) ([]Repo, time.Time, error) {
	w, err := ParseWindow(window)
	if err != nil {
		return nil, time.Time{}, err
	}
	var all []Repo
	at, err := s.load(ctx, "repos", &all)
	if err != nil {
		return nil, time.Time{}, err
	}
	since := s.now().Add(-w)
	snaps, err := s.Store.Snapshots(ctx, since)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i := range all {
		all[i].StarsAtStart = snaps[all[i].ID]
		if all[i].StarsAtStart > 0 {
			all[i].DeltaStars = all[i].Stars - all[i].StarsAtStart
		}
	}
	if topicID != "" {
		t, err := s.topic(ctx, topicID)
		if err != nil {
			return nil, time.Time{}, err
		}
		filtered := all[:0]
		for _, r := range all {
			if t.MatchesRepo(r) {
				filtered = append(filtered, r)
			}
		}
		all = filtered
	}
	out := RankRepos(all, w, s.now(), s.weights())
	SortRepos(out, order)
	return out, at, nil
}

// Papers returns the ranked list for a window and topic.
func (s *Service) Papers(ctx context.Context, window, topicID, order string) ([]Paper, time.Time, error) {
	w, err := ParseWindow(window)
	if err != nil {
		return nil, time.Time{}, err
	}
	var all []Paper
	at, err := s.load(ctx, "papers", &all)
	if err != nil {
		return nil, time.Time{}, err
	}
	cutoff := s.now().Add(-w)
	recent := all[:0]
	for _, p := range all {
		if p.Published.IsZero() || p.Published.After(cutoff) {
			recent = append(recent, p)
		}
	}
	all = recent
	if topicID != "" {
		t, err := s.topic(ctx, topicID)
		if err != nil {
			return nil, time.Time{}, err
		}
		filtered := all[:0]
		for _, p := range all {
			if t.MatchesPaper(p) {
				filtered = append(filtered, p)
			}
		}
		all = filtered
	}
	out := RankPapers(all, w, s.now(), s.weights())
	SortPapers(out, order)
	return out, at, nil
}

func (s *Service) load(ctx context.Context, key string, into any) (time.Time, error) {
	data, at, err := s.Store.Cached(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return time.Time{}, nil // never refreshed: empty list, no error (offline-friendly)
	}
	if err != nil {
		return time.Time{}, err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return time.Time{}, nil
	}
	return at, nil
}

// ParseWindow validates a UI window label.
func ParseWindow(w string) (time.Duration, error) {
	if w == "" {
		return Windows["7d"], nil
	}
	d, ok := Windows[w]
	if !ok {
		return 0, fmt.Errorf("%w: window must be 7d|30d|90d|180d", ErrInvalid)
	}
	return d, nil
}

// ErrInvalid wraps validation failures (HTTP 422).
var ErrInvalid = errors.New("repopapers: invalid")

var topicIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// normalizeTopic gives the matcher lists their JSON array shape (never null).
func normalizeTopic(t Topic) Topic {
	for _, list := range []*[]string{&t.GitHubTopics, &t.Keywords, &t.Languages, &t.ArxivCategories} {
		if *list == nil {
			*list = []string{}
		}
	}
	return t
}

// Topics returns the stored topics, seeding the built-ins on first use.
func (s *Service) Topics(ctx context.Context) ([]Topic, error) {
	list, err := s.Store.Topics(ctx)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		for _, t := range BuiltinTopics() {
			t = normalizeTopic(t)
			if _, err := s.Store.PutTopic(ctx, t); err != nil {
				return nil, err
			}
			list = append(list, t)
		}
	}
	for i := range list {
		list[i] = normalizeTopic(list[i])
	}
	return list, nil
}

func (s *Service) topic(ctx context.Context, id string) (Topic, error) {
	list, err := s.Topics(ctx)
	if err != nil {
		return Topic{}, err
	}
	for _, t := range list {
		if t.ID == id {
			return t, nil
		}
	}
	return Topic{}, ErrNotFound
}

// PutTopic creates or updates a topic.
func (s *Service) PutTopic(ctx context.Context, t Topic) (Topic, error) {
	t.ID = strings.ToLower(strings.TrimSpace(t.ID))
	if !topicIDRE.MatchString(t.ID) {
		return Topic{}, fmt.Errorf("%w: id must be a slug (a-z, 0-9, -)", ErrInvalid)
	}
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > 60 {
		return Topic{}, fmt.Errorf("%w: name must be 1..60 characters", ErrInvalid)
	}
	if t.MinStars < 0 || t.MinStars > 1_000_000 {
		return Topic{}, fmt.Errorf("%w: minStars must be 0..1000000", ErrInvalid)
	}
	if len(t.Keywords)+len(t.GitHubTopics)+len(t.Languages)+len(t.ArxivCategories) > 64 {
		return Topic{}, fmt.Errorf("%w: too many matchers", ErrInvalid)
	}
	for _, v := range append(append(append(append([]string{}, t.Keywords...), t.GitHubTopics...), t.Languages...), t.ArxivCategories...) {
		if len(v) > 64 {
			return Topic{}, fmt.Errorf("%w: matcher %q is too long", ErrInvalid, v)
		}
	}
	return s.Store.PutTopic(ctx, normalizeTopic(t))
}

// DeleteTopic removes a topic.
func (s *Service) DeleteTopic(ctx context.Context, id string) error {
	return s.Store.DeleteTopic(ctx, id)
}

// State returns the caller's saved/hidden/read map.
func (s *Service) State(ctx context.Context, user string) (map[string]string, error) {
	return s.Store.UserState(ctx, user)
}

// SetState stores saved|hidden|read for one item ("" clears it).
func (s *Service) SetState(ctx context.Context, user, itemID, state string) error {
	if itemID == "" || len(itemID) > 200 {
		return fmt.Errorf("%w: invalid item id", ErrInvalid)
	}
	switch state {
	case "", "saved", "hidden", "read":
	default:
		return fmt.Errorf("%w: state must be saved|hidden|read or empty", ErrInvalid)
	}
	return s.Store.SetState(ctx, user, itemID, state)
}

// SourceNames are the sources an administrator can switch off. GitHub and arXiv feed the lists; Hugging Face only
// enriches papers.
var SourceNames = []string{"github", "arxiv", "huggingface"}

// IsSource reports whether name is a known source.
func IsSource(name string) bool {
	for _, n := range SourceNames {
		if n == name {
			return true
		}
	}
	return false
}

// sourceEnabled reads the stored switch: a source without a row stays enabled, so an upgrade never stops a fetch.
func sourceEnabled(states map[string]bool, name string) bool {
	enabled, ok := states[name]
	return !ok || enabled
}

func (s *Service) sourceStates(ctx context.Context) map[string]bool {
	if s.Store == nil {
		return map[string]bool{}
	}
	states, err := s.Store.SourceStates(ctx)
	if err != nil {
		return map[string]bool{}
	}
	return states
}

// knownSource reports whether name is a source this installation actually reads: the three network sources, plus
// whatever the configured reader reports (the demo reader has its own single "demo" source).
func (s *Service) knownSource(name string) bool {
	if IsSource(name) {
		return true
	}
	if s.Src == nil {
		return false
	}
	for _, st := range s.Src.Status() {
		if st.Name == name {
			return true
		}
	}
	return false
}

// SetSourceEnabled stores the on/off switch for one source. A disabled source is skipped by the next Refresh and the
// cached items stay available, so turning a source off never empties the page.
func (s *Service) SetSourceEnabled(ctx context.Context, name string, enabled bool) error {
	if !s.knownSource(name) {
		return fmt.Errorf("%w: unknown source %q", ErrInvalid, name)
	}
	if s.Store == nil {
		return errors.New("repopapers: not configured")
	}
	return s.Store.SetSourceState(ctx, name, enabled)
}

// SourceList reports per-source health and the stored switch.
func (s *Service) SourceList(ctx context.Context) []SourceStatus {
	if s.Src == nil {
		return []SourceStatus{}
	}
	list := s.Src.Status()
	states := s.sourceStates(ctx)
	for i := range list {
		list[i].Enabled = sourceEnabled(states, list[i].Name)
	}
	return list
}
