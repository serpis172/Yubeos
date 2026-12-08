package repopapers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Store is the persistence interface (SQLite in production, memory in --demo/tests).
type Store interface {
	Cached(ctx context.Context, key string) ([]byte, time.Time, error)
	PutCache(ctx context.Context, key string, data []byte, at time.Time) error
	Snapshots(ctx context.Context, since time.Time) (map[string]int, error)
	PutSnapshots(ctx context.Context, repos []Repo, at time.Time) error
	Topics(ctx context.Context) ([]Topic, error)
	PutTopic(ctx context.Context, t Topic) (Topic, error)
	DeleteTopic(ctx context.Context, id string) error
	// SourceStates is the explicit on/off switch per source; a missing name means enabled.
	SourceStates(ctx context.Context) (map[string]bool, error)
	SetSourceState(ctx context.Context, name string, enabled bool) error
	UserState(ctx context.Context, user string) (map[string]string, error)
	SetState(ctx context.Context, user, itemID, state string) error
	// Library is the caller's own reading list (docs/modules/repo-papers.md §7).
	Library(ctx context.Context, user string) ([]LibraryItem, error)
	PutLibraryItem(ctx context.Context, user string, it LibraryItem) (LibraryItem, error)
	DeleteLibraryItem(ctx context.Context, user string, id int64) error
}

// LibraryItem is one entry of a user's personal library: a link, a repository or a paper, with a note and tags.
type LibraryItem struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Note      string    `json:"note,omitempty"`
	Tags      []string  `json:"tags"`
	Kind      string    `json:"kind"` // link | repo | paper
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DB is the SQLite store (migration 0008).
type DB struct {
	SQL *sql.DB
	Now func() time.Time
}

var ErrNotFound = errors.New("repopapers: not found")

func (d DB) Cached(ctx context.Context, key string) ([]byte, time.Time, error) {
	var (
		data string
		at   int64
	)
	err := d.SQL.QueryRowContext(ctx, `SELECT data, fetched_at FROM rp_cache WHERE cache_key=?`, key).Scan(&data, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrNotFound
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return []byte(data), time.UnixMilli(at), nil
}

func (d DB) PutCache(ctx context.Context, key string, data []byte, at time.Time) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO rp_cache(cache_key, data, fetched_at) VALUES(?,?,?)
		ON CONFLICT(cache_key) DO UPDATE SET data=excluded.data, fetched_at=excluded.fetched_at`, key, string(data), at.UnixMilli())
	return err
}

func (d DB) Snapshots(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT repo_id, stars FROM rp_snapshots s WHERE taken_at =
		(SELECT MIN(taken_at) FROM rp_snapshots WHERE repo_id=s.repo_id AND taken_at >= ?)`, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var stars int
		if err := rows.Scan(&id, &stars); err != nil {
			return nil, err
		}
		out[id] = stars
	}
	return out, rows.Err()
}

func (d DB) PutSnapshots(ctx context.Context, repos []Repo, at time.Time) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO rp_snapshots(repo_id, taken_at, stars, forks, pushed_at) VALUES(?,?,?,?,?)
		ON CONFLICT(repo_id, taken_at) DO UPDATE SET stars=excluded.stars, forks=excluded.forks, pushed_at=excluded.pushed_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range repos {
		if _, err := stmt.ExecContext(ctx, r.ID, at.UnixMilli(), r.Stars, r.Forks, r.PushedAt.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d DB) Topics(ctx context.Context) ([]Topic, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT spec FROM rp_topics ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Topic{}
	for rows.Next() {
		var spec string
		if err := rows.Scan(&spec); err != nil {
			return nil, err
		}
		var t Topic
		if json.Unmarshal([]byte(spec), &t) == nil && t.ID != "" {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func (d DB) PutTopic(ctx context.Context, t Topic) (Topic, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	spec, err := json.Marshal(t)
	if err != nil {
		return Topic{}, err
	}
	_, err = d.SQL.ExecContext(ctx, `INSERT INTO rp_topics(id, name, spec, builtin, updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, spec=excluded.spec, updated_at=excluded.updated_at`,
		t.ID, t.Name, string(spec), b2i(t.Builtin), now().UnixMilli())
	if err != nil {
		return Topic{}, err
	}
	return t, nil
}

func (d DB) DeleteTopic(ctx context.Context, id string) error {
	res, err := d.SQL.ExecContext(ctx, `DELETE FROM rp_topics WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (d DB) SourceStates(ctx context.Context) (map[string]bool, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT name, enabled FROM rp_source_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		var enabled int
		if err := rows.Scan(&name, &enabled); err != nil {
			return nil, err
		}
		out[name] = enabled != 0
	}
	return out, rows.Err()
}

func (d DB) SetSourceState(ctx context.Context, name string, enabled bool) error {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO rp_source_state(name, enabled, updated_at) VALUES(?,?,?)
		ON CONFLICT(name) DO UPDATE SET enabled=excluded.enabled, updated_at=excluded.updated_at`,
		name, b2i(enabled), now().UnixMilli())
	return err
}

func (d DB) UserState(ctx context.Context, user string) (map[string]string, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT item_id, state FROM rp_user_state WHERE username=?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

func (d DB) SetState(ctx context.Context, user, itemID, state string) error {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	if state == "" {
		_, err := d.SQL.ExecContext(ctx, `DELETE FROM rp_user_state WHERE username=? AND item_id=?`, user, itemID)
		return err
	}
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO rp_user_state(username, item_id, state, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(username, item_id) DO UPDATE SET state=excluded.state, updated_at=excluded.updated_at`,
		user, itemID, state, now().UnixMilli())
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d DB) String() string { return fmt.Sprintf("repopapers.DB(%p)", d.SQL) }

// Mem is the in-memory store.
type Mem struct {
	cache      map[string][]byte
	cacheAt    map[string]time.Time
	snaps      map[string]map[int64]int // repo id → (snapshot time → stars)
	topics     map[string]Topic
	sources    map[string]bool
	states     map[string]map[string]string
	library    map[string]map[int64]LibraryItem // username → (id → item)
	librarySeq int64
}

func NewMem() *Mem {
	return &Mem{cache: map[string][]byte{}, cacheAt: map[string]time.Time{}, snaps: map[string]map[int64]int{},
		topics: map[string]Topic{}, sources: map[string]bool{}, states: map[string]map[string]string{}, library: map[string]map[int64]LibraryItem{}}
}

func (m *Mem) Cached(_ context.Context, key string) ([]byte, time.Time, error) {
	if b, ok := m.cache[key]; ok {
		return b, m.cacheAt[key], nil
	}
	return nil, time.Time{}, ErrNotFound
}

func (m *Mem) PutCache(_ context.Context, key string, data []byte, at time.Time) error {
	m.cache[key] = data
	m.cacheAt[key] = at
	return nil
}

func (m *Mem) Snapshots(_ context.Context, since time.Time) (map[string]int, error) {
	out := map[string]int{}
	for id, byAt := range m.snaps {
		best := int64(-1)
		for at := range byAt {
			if at >= since.UnixMilli() && (best == -1 || at < best) {
				best = at
			}
		}
		if best >= 0 {
			out[id] = byAt[best]
		}
	}
	return out, nil
}

func (m *Mem) PutSnapshots(_ context.Context, repos []Repo, at time.Time) error {
	for _, r := range repos {
		if m.snaps[r.ID] == nil {
			m.snaps[r.ID] = map[int64]int{}
		}
		m.snaps[r.ID][at.UnixMilli()] = r.Stars
	}
	return nil
}

func (m *Mem) Topics(context.Context) ([]Topic, error) {
	out := []Topic{}
	for _, t := range m.topics {
		out = append(out, t)
	}
	return out, nil
}

func (m *Mem) PutTopic(_ context.Context, t Topic) (Topic, error) {
	m.topics[t.ID] = t
	return t, nil
}

func (m *Mem) DeleteTopic(_ context.Context, id string) error {
	if _, ok := m.topics[id]; !ok {
		return ErrNotFound
	}
	delete(m.topics, id)
	return nil
}

func (m *Mem) SourceStates(context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	for k, v := range m.sources {
		out[k] = v
	}
	return out, nil
}

func (m *Mem) SetSourceState(_ context.Context, name string, enabled bool) error {
	m.sources[name] = enabled
	return nil
}

func (m *Mem) UserState(_ context.Context, user string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range m.states[user] {
		out[k] = v
	}
	return out, nil
}

func (m *Mem) SetState(_ context.Context, user, itemID, state string) error {
	if m.states[user] == nil {
		m.states[user] = map[string]string{}
	}
	if state == "" {
		delete(m.states[user], itemID)
		return nil
	}
	m.states[user][itemID] = state
	return nil
}
