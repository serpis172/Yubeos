// Package audit is the append-only, hash-chained audit log (docs/SECURITY.md §7).
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/db"
)

// Result values stored in audit_log.result.
const (
	OK     = "ok"
	Fail   = "fail"
	Denied = "denied"
)

// Entry is one audit event. Params must already be free of secrets (use Redact).
type Entry struct {
	Actor, Role, IP, ReqID string
	Action, Target         string
	Params                 map[string]any
	Result                 string
	JobID                  string
}

// Log writes and verifies the chain.
type Log struct {
	db  *db.DB
	clk clock.Clock
	log *slog.Logger
	mu  sync.Mutex
}

func New(d *db.DB, clk clock.Clock, log *slog.Logger) *Log {
	if log == nil {
		log = slog.Default()
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Log{db: d, clk: clk, log: log.With("audit", true)}
}

var secretKeys = []string{"password", "passwd", "secret", "token", "code", "totp", "recovery", "csrf", "cookie", "key"}

// Redact returns a copy of params with values of secret-looking keys replaced by "[redacted]".
func Redact(params map[string]any) map[string]any {
	if params == nil {
		return nil
	}
	out := make(map[string]any, len(params))
	for k, v := range params {
		lk := strings.ToLower(k)
		redacted := false
		for _, s := range secretKeys {
			if strings.Contains(lk, s) {
				redacted = true
				break
			}
		}
		if redacted {
			out[k] = "[redacted]"
		} else {
			out[k] = v
		}
	}
	return out
}

func entryHash(prev []byte, ts int64, e Entry, params string) [32]byte {
	h := sha256.New()
	h.Write(prev)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(ts))
	h.Write(b[:])
	for _, f := range []string{e.Actor, e.Role, e.IP, e.ReqID, e.Action, e.Target, params, e.Result, e.JobID} {
		h.Write([]byte(f))
		h.Write([]byte{0x1f})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Append adds an entry to the chain and mirrors it to the structured log. It never returns the entry's
// params to callers; errors are returned so security-critical callers can fail closed if they choose.
func (l *Log) Append(ctx context.Context, e Entry) error {
	if e.Action == "" || (e.Result != OK && e.Result != Fail && e.Result != Denied) {
		return fmt.Errorf("audit: invalid entry (action=%q result=%q)", e.Action, e.Result)
	}
	paramsJSON := ""
	if e.Params != nil {
		b, err := json.Marshal(Redact(e.Params))
		if err != nil {
			return fmt.Errorf("audit: params: %w", err)
		}
		paramsJSON = string(b)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ts := l.clk.Now().UnixMilli()
	err := l.db.InTx(ctx, func(tx *sql.Tx) error {
		var prev []byte
		if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&prev); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		h := entryHash(prev, ts, e, paramsJSON)
		var params any
		if paramsJSON != "" {
			params = paramsJSON
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO audit_log(ts, actor, role, ip, req_id, action, target, params, result, job_id, prev_hash, hash)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			ts, nullable(e.Actor), nullable(e.Role), nullable(e.IP), nullable(e.ReqID), e.Action, nullable(e.Target),
			params, e.Result, nullable(e.JobID), prev, h[:])
		return err
	})
	if err != nil {
		l.log.Error("audit append failed", "action", e.Action, "err", err)
		return err
	}
	l.log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor, "target", e.Target, "ip", e.IP, "reqId", e.ReqID)
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ErrChainBroken is returned by Verify when a row was modified, removed or reordered.
var ErrChainBroken = errors.New("audit: hash chain broken")

// Row is one stored entry as read back by the viewer (docs/SECURITY.md §7). Params are already redacted when stored.
type Row struct {
	ID     int64           `json:"id"`
	TS     int64           `json:"ts"` // Unix milliseconds
	Actor  string          `json:"actor,omitempty"`
	Role   string          `json:"role,omitempty"`
	IP     string          `json:"ip,omitempty"`
	ReqID  string          `json:"reqId,omitempty"`
	Action string          `json:"action"`
	Target string          `json:"target,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result string          `json:"result"`
	JobID  string          `json:"jobId,omitempty"`
}

// Filter selects audit rows for the viewer. Zero values mean "no bound"; AfterID is the pagination cursor
// (rows are ordered by id, oldest first, exactly like the chain).
type Filter struct {
	Actor   string
	Action  string
	From    int64 // inclusive, Unix milliseconds
	To      int64 // inclusive, Unix milliseconds
	AfterID int64
	Limit   int
}

// MaxFilterLimit caps one page so a request can never read the whole table into memory.
const MaxFilterLimit = 200

// List returns at most Filter.Limit rows (default 50, capped at MaxFilterLimit).
func (l *Log) List(ctx context.Context, f Filter) ([]Row, error) {
	var q strings.Builder
	q.WriteString(`SELECT id, ts, actor, role, ip, req_id, action, target, params, result, job_id FROM audit_log WHERE 1=1`)
	var args []any
	if f.Actor != "" {
		q.WriteString(` AND actor = ?`)
		args = append(args, f.Actor)
	}
	if f.Action != "" {
		q.WriteString(` AND action = ?`)
		args = append(args, f.Action)
	}
	if f.From > 0 {
		q.WriteString(` AND ts >= ?`)
		args = append(args, f.From)
	}
	if f.To > 0 {
		q.WriteString(` AND ts <= ?`)
		args = append(args, f.To)
	}
	if f.AfterID > 0 {
		q.WriteString(` AND id > ?`)
		args = append(args, f.AfterID)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > MaxFilterLimit {
		limit = MaxFilterLimit
	}
	q.WriteString(` ORDER BY id LIMIT ?`)
	args = append(args, limit)

	rows, err := l.db.QueryContext(ctx, q.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Row, 0, limit)
	for rows.Next() {
		var (
			r                      Row
			actor, role, ip, reqID sql.NullString
			target, params, jobID  sql.NullString
		)
		if err := rows.Scan(&r.ID, &r.TS, &actor, &role, &ip, &reqID, &r.Action, &target, &params, &r.Result, &jobID); err != nil {
			return nil, err
		}
		r.Actor, r.Role, r.IP, r.ReqID, r.Target, r.JobID = actor.String, role.String, ip.String, reqID.String, target.String, jobID.String
		if params.Valid && json.Valid([]byte(params.String)) {
			r.Params = json.RawMessage(params.String)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActorCount is one actor's event count inside a window.
type ActorCount struct {
	Actor string
	Count int
}

// RecentActors groups audit rows with the given action inside the window by actor.
func (l *Log) RecentActors(ctx context.Context, action string, window time.Duration) ([]ActorCount, error) {
	if window <= 0 {
		window = time.Hour
	}
	cutoff := l.clk.Now().Add(-window).UnixMilli()
	rows, err := l.db.QueryContext(ctx, `SELECT actor, COUNT(*) FROM audit_log WHERE action=? AND ts>=? AND actor IS NOT NULL GROUP BY actor ORDER BY 2 DESC, 1`, action, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActorCount
	for rows.Next() {
		var a ActorCount
		var actor sql.NullString
		if err := rows.Scan(&actor, &a.Count); err != nil {
			return nil, err
		}
		a.Actor = actor.String
		out = append(out, a)
	}
	return out, rows.Err()
}

// VerifyRange recomputes the chain over rows fromID..toID (0 = open end) and returns how many rows it checked.
// The first row is seeded with the stored hash of its predecessor, so a page whose predecessor was modified is
// reported too; a verify failure names the row and what is wrong with it.
func (l *Log) VerifyRange(ctx context.Context, fromID, toID int64) (int, error) {
	var prev []byte
	if fromID > 1 {
		if err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_log WHERE id < ? ORDER BY id DESC LIMIT 1`, fromID).Scan(&prev); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	q := `SELECT id, ts, actor, role, ip, req_id, action, target, params, result, job_id, prev_hash, hash FROM audit_log WHERE id >= ?`
	args := []any{fromID}
	if toID > 0 {
		q += ` AND id <= ?`
		args = append(args, toID)
	}
	q += ` ORDER BY id`
	rows, err := l.db.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var (
			id, ts                                 int64
			actor, role, ip, reqID, target, params sql.NullString
			jobID                                  sql.NullString
			action, result                         string
			storedPrev, hash                       []byte
		)
		if err := rows.Scan(&id, &ts, &actor, &role, &ip, &reqID, &action, &target, &params, &result, &jobID, &storedPrev, &hash); err != nil {
			return n, err
		}
		if !bytes.Equal(storedPrev, prev) {
			return n, fmt.Errorf("%w: row %d does not link to its predecessor", ErrChainBroken, id)
		}
		e := Entry{Actor: actor.String, Role: role.String, IP: ip.String, ReqID: reqID.String, Action: action, Target: target.String, Result: result, JobID: jobID.String}
		want := entryHash(prev, ts, e, params.String)
		if !bytes.Equal(want[:], hash) {
			return n, fmt.Errorf("%w: row %d content was modified", ErrChainBroken, id)
		}
		prev = hash
		n++
	}
	return n, rows.Err()
}

// Verify recomputes the chain and returns the number of verified rows.
func (l *Log) Verify(ctx context.Context) (int, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT id, ts, actor, role, ip, req_id, action, target, params, result, job_id, prev_hash, hash FROM audit_log ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var prev []byte
	n := 0
	for rows.Next() {
		var (
			id, ts                                        int64
			actor, role, ip, reqID, target, params, jobID sql.NullString
			action, result                                string
			storedPrev, hash                              []byte
		)
		if err := rows.Scan(&id, &ts, &actor, &role, &ip, &reqID, &action, &target, &params, &result, &jobID, &storedPrev, &hash); err != nil {
			return n, err
		}
		if !bytes.Equal(storedPrev, prev) {
			return n, fmt.Errorf("%w: row %d does not link to its predecessor", ErrChainBroken, id)
		}
		e := Entry{Actor: actor.String, Role: role.String, IP: ip.String, ReqID: reqID.String, Action: action, Target: target.String, Result: result, JobID: jobID.String}
		want := entryHash(prev, ts, e, params.String)
		if !bytes.Equal(want[:], hash) {
			return n, fmt.Errorf("%w: row %d content was modified", ErrChainBroken, id)
		}
		prev = hash
		n++
	}
	return n, rows.Err()
}
