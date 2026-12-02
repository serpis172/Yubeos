package shares

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Store persists shares.
type Store interface {
	List(ctx context.Context) ([]Share, error)
	Put(ctx context.Context, s Share) (Share, error)
	Delete(ctx context.Context, id string) error
}

// DB is the SQLite store (table shares, migration 0006).
type DB struct {
	SQL *sql.DB
	Now func() time.Time
}

func (d DB) List(ctx context.Context) ([]Share, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id, name, protocol, path, comment, read_only, guest_ok, browseable,
		time_machine, recycle_bin, valid_users, valid_groups, hosts_allow, enabled, created_at, updated_at
		FROM shares ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Share{}
	for rows.Next() {
		var (
			s                                  Share
			comment, users, groups, hosts      string
			ro, guest, browse, tm, recycle, en int
			created, updated                   int64
		)
		if err := rows.Scan(&s.ID, &s.Name, &s.Protocol, &s.Path, &comment, &ro, &guest, &browse, &tm, &recycle,
			&users, &groups, &hosts, &en, &created, &updated); err != nil {
			return nil, err
		}
		s.Comment, s.ReadOnly, s.GuestOK, s.Browseable = comment, ro != 0, guest != 0, browse != 0
		s.TimeMachine, s.RecycleBin, s.Enabled = tm != 0, recycle != 0, en != 0
		_ = json.Unmarshal([]byte(users), &s.ValidUsers)
		_ = json.Unmarshal([]byte(groups), &s.ValidGroups)
		_ = json.Unmarshal([]byte(hosts), &s.HostsAllow)
		s.CreatedAt, s.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d DB) Put(ctx context.Context, s Share) (Share, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	nowMs := now().UnixMilli()
	users, _ := json.Marshal(orEmpty(s.ValidUsers))
	groups, _ := json.Marshal(orEmpty(s.ValidGroups))
	hosts, _ := json.Marshal(orEmpty(s.HostsAllow))
	if s.ID == "" {
		s.ID = "shr_" + strings.ReplaceAll(strings.ToLower(s.Name), " ", "-")
		s.CreatedAt = time.UnixMilli(nowMs)
	}
	s.UpdatedAt = time.UnixMilli(nowMs)
	var existsID string
	err := d.SQL.QueryRowContext(ctx, `SELECT id FROM shares WHERE name=? COLLATE NOCASE AND id<>?`, s.Name, s.ID).Scan(&existsID)
	if err == nil {
		return Share{}, ErrExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Share{}, err
	}
	_, err = d.SQL.ExecContext(ctx, `INSERT INTO shares(id, name, protocol, path, comment, read_only, guest_ok, browseable,
		time_machine, recycle_bin, valid_users, valid_groups, hosts_allow, enabled, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, protocol=excluded.protocol, path=excluded.path,
		comment=excluded.comment, read_only=excluded.read_only, guest_ok=excluded.guest_ok,
		browseable=excluded.browseable, time_machine=excluded.time_machine, recycle_bin=excluded.recycle_bin,
		valid_users=excluded.valid_users, valid_groups=excluded.valid_groups, hosts_allow=excluded.hosts_allow,
		enabled=excluded.enabled, updated_at=excluded.updated_at`,
		s.ID, s.Name, s.Protocol, s.Path, s.Comment, b2i(s.ReadOnly), b2i(s.GuestOK), b2i(s.Browseable),
		b2i(s.TimeMachine), b2i(s.RecycleBin), string(users), string(groups), string(hosts), b2i(s.Enabled),
		s.CreatedAt.UnixMilli(), nowMs)
	if err != nil {
		return Share{}, err
	}
	return s, nil
}

func (d DB) Delete(ctx context.Context, id string) error {
	res, err := d.SQL.ExecContext(ctx, `DELETE FROM shares WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Mem is the in-memory store used by --demo and tests.
type Mem struct {
	mu sync.Mutex
	m  map[string]Share
}

func (m *Mem) List(context.Context) ([]Share, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Share{}
	for _, s := range m.m {
		out = append(out, s)
	}
	return out, nil
}

func (m *Mem) Put(_ context.Context, s Share) (Share, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]Share{}
	}
	for id, other := range m.m {
		if strings.EqualFold(other.Name, s.Name) && id != s.ID {
			return Share{}, ErrExists
		}
	}
	now := time.Now()
	if s.ID == "" {
		s.ID = "shr_" + strings.ReplaceAll(strings.ToLower(s.Name), " ", "-")
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	m.m[s.ID] = s
	return s, nil
}

func (m *Mem) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.m[id]; !ok {
		return ErrNotFound
	}
	delete(m.m, id)
	return nil
}

// MemoryApplier is the demo applier: it records the content it was given.
type MemoryApplier struct {
	mu   sync.Mutex
	byP  map[string]string
	Fail error // injected failure for tests
}

func (m *MemoryApplier) Apply(_ context.Context, protocol, content string) error {
	if m.Fail != nil {
		return m.Fail
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byP == nil {
		m.byP = map[string]string{}
	}
	m.byP[protocol] = content
	return nil
}

func (m *MemoryApplier) Current(_ context.Context, protocol string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byP[protocol] == "" {
		return "", nil
	}
	return Hash(m.byP[protocol]), nil
}

// PrivApplier applies configurations through yubeos-priv, which validates Samba's syntax before replacing the file.
type PrivApplier struct {
	Caller priv.Caller
	// Roots are the configured file roots: the helper re-resolves every exported path against them, because the
	// daemon's lexical check cannot see a symlink that leaves a root.
	Roots []string
}

func (p PrivApplier) Apply(ctx context.Context, protocol, content string) error {
	var out struct {
		Hash string `json:"hash"`
	}
	params := map[string]any{"content": content, "roots": p.Roots}
	return p.Caller.Call(ctx, "shares."+protocol, priv.Meta{}, params, &out)
}

// Current asks the helper for the hash of the installed files: yubeosd never reads /etc/samba itself.
func (p PrivApplier) Current(ctx context.Context, protocol string) (string, error) {
	var out struct {
		SMB string `json:"smb"`
		NFS string `json:"nfs"`
	}
	if err := p.Caller.Call(ctx, "shares.status", priv.Meta{}, nil, &out); err != nil {
		return "", err
	}
	if protocol == "nfs" {
		return out.NFS, nil
	}
	return out.SMB, nil
}
