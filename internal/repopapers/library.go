package repopapers

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Library kinds accepted by the personal library.
var libraryKinds = map[string]bool{"link": true, "repo": true, "paper": true}

const (
	maxLibraryTitle = 200
	maxLibraryURL   = 2048
	maxLibraryNote  = 2000
	maxLibraryTags  = 8
	maxLibraryTag   = 24
	maxLibraryItems = 5000
)

// NormalizeLibrary validates an item and returns it in stored form (tags trimmed and deduplicated, kind defaulted).
func NormalizeLibrary(it LibraryItem) (LibraryItem, error) {
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" || len(it.Title) > maxLibraryTitle {
		return LibraryItem{}, fmt.Errorf("%w: the title must be 1..%d characters", ErrInvalid, maxLibraryTitle)
	}
	it.URL = strings.TrimSpace(it.URL)
	if len(it.URL) > maxLibraryURL {
		return LibraryItem{}, fmt.Errorf("%w: the link is longer than %d characters", ErrInvalid, maxLibraryURL)
	}
	u, err := url.Parse(it.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return LibraryItem{}, fmt.Errorf("%w: the link must be an absolute http(s) URL", ErrInvalid)
	}
	it.Note = strings.TrimSpace(it.Note)
	if len(it.Note) > maxLibraryNote {
		return LibraryItem{}, fmt.Errorf("%w: the note is longer than %d characters", ErrInvalid, maxLibraryNote)
	}
	if it.Kind == "" {
		it.Kind = "link"
	}
	if !libraryKinds[it.Kind] {
		return LibraryItem{}, fmt.Errorf("%w: kind must be link, repo or paper", ErrInvalid)
	}
	seen := map[string]bool{}
	tags := make([]string, 0, len(it.Tags))
	for _, tag := range it.Tags {
		tag = strings.TrimSpace(tag)
		key := strings.ToLower(tag)
		if tag == "" || seen[key] {
			continue
		}
		if len(tag) > maxLibraryTag {
			return LibraryItem{}, fmt.Errorf("%w: the tag %q is longer than %d characters", ErrInvalid, tag, maxLibraryTag)
		}
		if len(tags) >= maxLibraryTags {
			return LibraryItem{}, fmt.Errorf("%w: at most %d tags per item", ErrInvalid, maxLibraryTags)
		}
		for _, r := range tag {
			ok := r == '-' || r == '_' || r == ':' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
			if !ok {
				return LibraryItem{}, fmt.Errorf("%w: the tag %q may only contain letters, digits, '-', '_', ':' or '.'", ErrInvalid, tag)
			}
		}
		seen[key] = true
		tags = append(tags, tag)
	}
	it.Tags = tags
	return it, nil
}

// Library returns the caller's items, filtered by a free-text query and a tag and ordered by `sort` (recent, oldest,
// title). Filtering and ordering happen here so the page and the API agree.
func (s *Service) Library(ctx context.Context, user, query, tag, order string) ([]LibraryItem, error) {
	items, err := s.Store.Library(ctx, user)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	tag = strings.ToLower(strings.TrimSpace(tag))
	out := make([]LibraryItem, 0, len(items))
	for _, it := range items {
		if tag != "" {
			match := false
			for _, t := range it.Tags {
				if strings.ToLower(t) == tag {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(it.Title + " " + it.Note + " " + it.URL + " " + strings.Join(it.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, it)
	}
	switch order {
	case "oldest":
		sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.Before(out[j].UpdatedAt) })
	case "title":
		sort.SliceStable(out, func(i, j int) bool {
			a, b := strings.ToLower(out[i].Title), strings.ToLower(out[j].Title)
			if a != b {
				return a < b
			}
			return out[i].ID < out[j].ID
		})
	default: // recent
		sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	}
	return out, nil
}

// AddLibraryItem validates and stores a new item for the caller.
func (s *Service) AddLibraryItem(ctx context.Context, user string, it LibraryItem) (LibraryItem, error) {
	if user == "" {
		return LibraryItem{}, fmt.Errorf("%w: no account", ErrInvalid)
	}
	clean, err := NormalizeLibrary(it)
	if err != nil {
		return LibraryItem{}, err
	}
	clean.ID = 0
	now := s.now()
	clean.CreatedAt, clean.UpdatedAt = now, now
	if n, err := s.Store.Library(ctx, user); err == nil && len(n) >= maxLibraryItems {
		return LibraryItem{}, fmt.Errorf("%w: the library holds at most %d items", ErrInvalid, maxLibraryItems)
	}
	return s.Store.PutLibraryItem(ctx, user, clean)
}

// UpdateLibraryItem rewrites one item of the caller. An item of another account is ErrNotFound.
func (s *Service) UpdateLibraryItem(ctx context.Context, user string, it LibraryItem) (LibraryItem, error) {
	if it.ID <= 0 {
		return LibraryItem{}, fmt.Errorf("%w: an item id is required", ErrInvalid)
	}
	clean, err := NormalizeLibrary(it)
	if err != nil {
		return LibraryItem{}, err
	}
	existing, err := s.Store.Library(ctx, user)
	if err != nil {
		return LibraryItem{}, err
	}
	found := false
	for _, e := range existing {
		if e.ID == it.ID {
			clean.CreatedAt = e.CreatedAt
			found = true
			break
		}
	}
	if !found {
		return LibraryItem{}, ErrNotFound
	}
	clean.UpdatedAt = s.now()
	return s.Store.PutLibraryItem(ctx, user, clean)
}

// DeleteLibraryItem removes one item of the caller.
func (s *Service) DeleteLibraryItem(ctx context.Context, user string, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: an item id is required", ErrInvalid)
	}
	return s.Store.DeleteLibraryItem(ctx, user, id)
}

// ---- SQLite store ------------------------------------------------------------------------------------------------

func splitTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func (d DB) Library(ctx context.Context, user string) ([]LibraryItem, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id, title, url, note, tags, kind, created_at, updated_at
		FROM rp_library WHERE username=? ORDER BY updated_at DESC, id DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryItem{}
	for rows.Next() {
		var it LibraryItem
		var tags string
		var created, updated int64
		if err := rows.Scan(&it.ID, &it.Title, &it.URL, &it.Note, &tags, &it.Kind, &created, &updated); err != nil {
			return nil, err
		}
		it.Tags = splitTags(tags)
		it.CreatedAt, it.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (d DB) PutLibraryItem(ctx context.Context, user string, it LibraryItem) (LibraryItem, error) {
	if it.ID == 0 {
		res, err := d.SQL.ExecContext(ctx, `INSERT INTO rp_library(username, title, url, note, tags, kind, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?)`,
			user, it.Title, it.URL, it.Note, strings.Join(it.Tags, ","), it.Kind, it.CreatedAt.UnixMilli(), it.UpdatedAt.UnixMilli())
		if err != nil {
			return LibraryItem{}, err
		}
		it.ID, _ = res.LastInsertId()
		return it, nil
	}
	res, err := d.SQL.ExecContext(ctx, `UPDATE rp_library SET title=?, url=?, note=?, tags=?, kind=?, updated_at=?
		WHERE id=? AND username=?`,
		it.Title, it.URL, it.Note, strings.Join(it.Tags, ","), it.Kind, it.UpdatedAt.UnixMilli(), it.ID, user)
	if err != nil {
		return LibraryItem{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return LibraryItem{}, ErrNotFound
	}
	return it, nil
}

func (d DB) DeleteLibraryItem(ctx context.Context, user string, id int64) error {
	res, err := d.SQL.ExecContext(ctx, `DELETE FROM rp_library WHERE id=? AND username=?`, id, user)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- memory store ------------------------------------------------------------------------------------------------

func (m *Mem) Library(_ context.Context, user string) ([]LibraryItem, error) {
	out := make([]LibraryItem, 0, len(m.library[user]))
	for _, it := range m.library[user] {
		cp := it
		cp.Tags = append([]string(nil), it.Tags...)
		out = append(out, cp)
	}
	return out, nil
}

func (m *Mem) PutLibraryItem(_ context.Context, user string, it LibraryItem) (LibraryItem, error) {
	if m.library[user] == nil {
		m.library[user] = map[int64]LibraryItem{}
	}
	if it.ID == 0 {
		m.librarySeq++
		it.ID = m.librarySeq
	}
	m.library[user][it.ID] = it
	return it, nil
}

func (m *Mem) DeleteLibraryItem(_ context.Context, user string, id int64) error {
	if _, ok := m.library[user][id]; !ok {
		return ErrNotFound
	}
	delete(m.library[user], id)
	return nil
}
