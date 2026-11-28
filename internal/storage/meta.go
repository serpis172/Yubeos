package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

// MetaDB stores disk metadata in SQLite (table disk_meta), keyed by the stable disk id.
type MetaDB struct {
	SQL *sql.DB
	Now func() time.Time
}

func (m MetaDB) All(ctx context.Context) (map[string]Meta, error) {
	rows, err := m.SQL.QueryContext(ctx, `SELECT disk_id, alias, tags FROM disk_meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Meta{}
	for rows.Next() {
		var (
			id, alias, tags string
		)
		if err := rows.Scan(&id, &alias, &tags); err != nil {
			return nil, err
		}
		meta := Meta{Alias: alias, Tags: []string{}}
		_ = json.Unmarshal([]byte(tags), &meta.Tags)
		out[id] = meta
	}
	return out, rows.Err()
}

func (m MetaDB) Put(ctx context.Context, diskID string, meta Meta) (Meta, error) {
	if meta.Tags == nil {
		meta.Tags = []string{}
	}
	b, err := json.Marshal(meta.Tags)
	if err != nil {
		return Meta{}, err
	}
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	_, err = m.SQL.ExecContext(ctx, `INSERT INTO disk_meta(disk_id, alias, tags, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(disk_id) DO UPDATE SET alias=excluded.alias, tags=excluded.tags, updated_at=excluded.updated_at`,
		diskID, meta.Alias, string(b), now().UnixMilli())
	if err != nil {
		return Meta{}, err
	}
	return meta, nil
}

// MetaMem is the in-memory store used by --demo and tests.
type MetaMem struct {
	mu sync.Mutex
	m  map[string]Meta
}

func (m *MetaMem) All(context.Context) (map[string]Meta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]Meta{}
	for k, v := range m.m {
		out[k] = v
	}
	return out, nil
}

func (m *MetaMem) Put(_ context.Context, id string, meta Meta) (Meta, error) {
	if meta.Tags == nil {
		meta.Tags = []string{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]Meta{}
	}
	m.m[id] = meta
	return meta, nil
}
