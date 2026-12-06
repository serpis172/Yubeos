package health

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// Alert is one row of the inbox. Timestamps are Unix milliseconds; the optional ones are 0 when unset so the JSON
// stays small and the page does not have to render null.
type Alert struct {
	ID             int64    `json:"id"`
	Rule           string   `json:"rule"`
	Subject        string   `json:"subject"`
	Severity       Severity `json:"severity"`
	Title          string   `json:"title"`
	Detail         string   `json:"detail,omitempty"`
	State          string   `json:"state"`
	OpenedAt       int64    `json:"openedAt"`
	UpdatedAt      int64    `json:"updatedAt"`
	AcknowledgedAt int64    `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy string   `json:"acknowledgedBy,omitempty"`
	SilencedUntil  int64    `json:"silencedUntil,omitempty"`
	NotifiedAt     int64    `json:"notifiedAt,omitempty"`
}

// States of an alert row.
const (
	StateOpen         = "open"
	StateAcknowledged = "acknowledged"
	StateResolved     = "resolved"
)

// Store persists alerts. Raise must be idempotent per (rule, subject): a poll that sees the same problem again
// updates the existing row instead of opening a second one.
type Store interface {
	List(ctx context.Context, includeResolved bool, limit int) ([]Alert, error)
	OpenAll(ctx context.Context) ([]Alert, error)
	Raise(ctx context.Context, f Finding, now time.Time) (Alert, bool, error)
	Resolve(ctx context.Context, rule, subject string, now time.Time) error
	Acknowledge(ctx context.Context, id int64, actor string, now time.Time) (Alert, error)
	Silence(ctx context.Context, id int64, until, now time.Time) (Alert, error)
	MarkNotified(ctx context.Context, id int64, now time.Time) error
}

// MaxList caps one page of the inbox.
const MaxList = 200

// resolvedRetention is how many resolved rows are kept for history; the inbox is bounded on purpose.
const resolvedRetention = 500

// SQLStore keeps alerts in SQLite (tables alerts, migration 0013).
type SQLStore struct {
	SQL *sql.DB
}

const alertColumns = `id, rule, subject, severity, title, detail, state, opened_at, updated_at,
	COALESCE(acknowledged_at, 0), COALESCE(acknowledged_by, ''), COALESCE(silenced_until, 0), COALESCE(notified_at, 0)`

func scanAlert(s interface{ Scan(...any) error }) (Alert, error) {
	var a Alert
	var sev string
	if err := s.Scan(&a.ID, &a.Rule, &a.Subject, &sev, &a.Title, &a.Detail, &a.State, &a.OpenedAt, &a.UpdatedAt,
		&a.AcknowledgedAt, &a.AcknowledgedBy, &a.SilencedUntil, &a.NotifiedAt); err != nil {
		return Alert{}, err
	}
	a.Severity = Severity(sev)
	return a, nil
}

// List returns the newest rows first: open problems when includeResolved is false, the history otherwise.
func (s *SQLStore) List(ctx context.Context, includeResolved bool, limit int) ([]Alert, error) {
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	q := `SELECT ` + alertColumns + ` FROM alerts`
	if !includeResolved {
		q += ` WHERE state <> '` + StateResolved + `'`
	}
	q += ` ORDER BY CASE state WHEN 'open' THEN 0 WHEN 'acknowledged' THEN 1 ELSE 2 END, updated_at DESC LIMIT ?`
	rows, err := s.SQL.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Alert, 0, limit)
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// OpenAll returns the rows the evaluator keeps in sync (open and acknowledged).
func (s *SQLStore) OpenAll(ctx context.Context) ([]Alert, error) {
	rows, err := s.SQL.QueryContext(ctx, `SELECT `+alertColumns+` FROM alerts WHERE state <> ?`, StateResolved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Raise inserts the finding or refreshes the row that already tracks it. The second return value reports whether the
// alert is new, which is what decides a notification.
func (s *SQLStore) Raise(ctx context.Context, f Finding, now time.Time) (Alert, bool, error) {
	ms := now.UnixMilli()
	row := s.SQL.QueryRowContext(ctx, `SELECT `+alertColumns+` FROM alerts WHERE rule = ? AND subject = ? AND state <> ?`,
		f.Rule, f.Subject, StateResolved)
	existing, err := scanAlert(row)
	switch {
	case err == nil:
		if existing.Severity == f.Severity && existing.Title == f.Title && existing.Detail == f.Detail {
			return existing, false, nil // unchanged: do not touch updated_at, the row has not moved
		}
		if _, err := s.SQL.ExecContext(ctx,
			`UPDATE alerts SET severity = ?, title = ?, detail = ?, updated_at = ? WHERE id = ?`,
			string(f.Severity), f.Title, f.Detail, ms, existing.ID); err != nil {
			return Alert{}, false, err
		}
		existing.Severity, existing.Title, existing.Detail, existing.UpdatedAt = f.Severity, f.Title, f.Detail, ms
		return existing, false, nil
	case errors.Is(err, sql.ErrNoRows):
		res, err := s.SQL.ExecContext(ctx,
			`INSERT INTO alerts(rule, subject, severity, title, detail, state, opened_at, updated_at) VALUES(?,?,?,?,?,?,?,?)`,
			f.Rule, f.Subject, string(f.Severity), f.Title, f.Detail, StateOpen, ms, ms)
		if err != nil {
			return Alert{}, false, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return Alert{}, false, err
		}
		return Alert{ID: id, Rule: f.Rule, Subject: f.Subject, Severity: f.Severity, Title: f.Title, Detail: f.Detail,
			State: StateOpen, OpenedAt: ms, UpdatedAt: ms}, true, nil
	default:
		return Alert{}, false, err
	}
}

// Resolve closes the row for a subject that is healthy again and bounds the history kept behind it.
func (s *SQLStore) Resolve(ctx context.Context, rule, subject string, now time.Time) error {
	if _, err := s.SQL.ExecContext(ctx,
		`UPDATE alerts SET state = ?, updated_at = ?, silenced_until = NULL WHERE rule = ? AND subject = ? AND state <> ?`,
		StateResolved, now.UnixMilli(), rule, subject, StateResolved); err != nil {
		return err
	}
	_, err := s.SQL.ExecContext(ctx,
		`DELETE FROM alerts WHERE state = ? AND id NOT IN (SELECT id FROM alerts WHERE state = ? ORDER BY updated_at DESC LIMIT ?)`,
		StateResolved, StateResolved, resolvedRetention)
	return err
}

func (s *SQLStore) get(ctx context.Context, id int64) (Alert, error) {
	a, err := scanAlert(s.SQL.QueryRowContext(ctx, `SELECT `+alertColumns+` FROM alerts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Alert{}, ErrNotFound
	}
	return a, err
}

// Acknowledge marks an open alert as seen without pretending it is gone; resolving stays the evaluator's job.
func (s *SQLStore) Acknowledge(ctx context.Context, id int64, actor string, now time.Time) (Alert, error) {
	ms := now.UnixMilli()
	res, err := s.SQL.ExecContext(ctx,
		`UPDATE alerts SET state = ?, acknowledged_at = ?, acknowledged_by = ?, updated_at = ? WHERE id = ? AND state = ?`,
		StateAcknowledged, ms, actor, ms, id, StateOpen)
	if err != nil {
		return Alert{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Alert{}, err
	} else if n == 0 {
		a, err := s.get(ctx, id)
		if err != nil {
			return Alert{}, err
		}
		return Alert{}, &StateError{Alert: a}
	}
	return s.get(ctx, id)
}

// StateError reports an alert that exists but cannot change the way the caller asked.
type StateError struct{ Alert Alert }

func (e *StateError) Error() string {
	return "health: alert " + e.Alert.State + " and cannot be changed that way"
}

func (e *StateError) Is(target error) bool { return target == ErrState }

// Silence mutes delivery for a row until the given time. An empty until (zero) clears the silence.
func (s *SQLStore) Silence(ctx context.Context, id int64, until, now time.Time) (Alert, error) {
	var value any
	if !until.IsZero() {
		value = until.UnixMilli()
	}
	res, err := s.SQL.ExecContext(ctx, `UPDATE alerts SET silenced_until = ?, updated_at = ? WHERE id = ? AND state <> ?`,
		value, now.UnixMilli(), id, StateResolved)
	if err != nil {
		return Alert{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Alert{}, err
	} else if n == 0 {
		a, err := s.get(ctx, id)
		if err != nil {
			return Alert{}, err
		}
		return Alert{}, &StateError{Alert: a}
	}
	return s.get(ctx, id)
}

func (s *SQLStore) MarkNotified(ctx context.Context, id int64, now time.Time) error {
	_, err := s.SQL.ExecContext(ctx, `UPDATE alerts SET notified_at = ? WHERE id = ?`, now.UnixMilli(), id)
	return err
}

// MemStore is the in-memory store used by tests (the daemon always uses SQLite, even in --demo).
type MemStore struct {
	Next int64
	Rows []Alert
}

func (m *MemStore) List(_ context.Context, includeResolved bool, limit int) ([]Alert, error) {
	out := make([]Alert, 0, len(m.Rows))
	for _, a := range m.Rows {
		if !includeResolved && a.State == StateResolved {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) OpenAll(context.Context) ([]Alert, error) {
	var out []Alert
	for _, a := range m.Rows {
		if a.State != StateResolved {
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *MemStore) Raise(_ context.Context, f Finding, now time.Time) (Alert, bool, error) {
	ms := now.UnixMilli()
	for i := range m.Rows {
		a := &m.Rows[i]
		if a.Rule == f.Rule && a.Subject == f.Subject && a.State != StateResolved {
			a.Severity, a.Title, a.Detail = f.Severity, f.Title, f.Detail
			return *a, false, nil
		}
	}
	m.Next++
	a := Alert{ID: m.Next, Rule: f.Rule, Subject: f.Subject, Severity: f.Severity, Title: f.Title, Detail: f.Detail,
		State: StateOpen, OpenedAt: ms, UpdatedAt: ms}
	m.Rows = append(m.Rows, a)
	return a, true, nil
}

func (m *MemStore) Resolve(_ context.Context, rule, subject string, now time.Time) error {
	for i := range m.Rows {
		a := &m.Rows[i]
		if a.Rule == rule && a.Subject == subject && a.State != StateResolved {
			a.State, a.UpdatedAt, a.SilencedUntil = StateResolved, now.UnixMilli(), 0
		}
	}
	return nil
}

func (m *MemStore) Acknowledge(_ context.Context, id int64, actor string, now time.Time) (Alert, error) {
	for i := range m.Rows {
		a := &m.Rows[i]
		if a.ID != id {
			continue
		}
		if a.State != StateOpen {
			return Alert{}, &StateError{Alert: *a}
		}
		a.State, a.AcknowledgedAt, a.AcknowledgedBy, a.UpdatedAt = StateAcknowledged, now.UnixMilli(), actor, now.UnixMilli()
		return *a, nil
	}
	return Alert{}, ErrNotFound
}

func (m *MemStore) Silence(_ context.Context, id int64, until, now time.Time) (Alert, error) {
	for i := range m.Rows {
		a := &m.Rows[i]
		if a.ID != id {
			continue
		}
		if a.State == StateResolved {
			return Alert{}, &StateError{Alert: *a}
		}
		if until.IsZero() {
			a.SilencedUntil = 0
		} else {
			a.SilencedUntil = until.UnixMilli()
		}
		a.UpdatedAt = now.UnixMilli()
		return *a, nil
	}
	return Alert{}, ErrNotFound
}

func (m *MemStore) MarkNotified(_ context.Context, id int64, now time.Time) error {
	for i := range m.Rows {
		if m.Rows[i].ID == id {
			m.Rows[i].NotifiedAt = now.UnixMilli()
		}
	}
	return nil
}
