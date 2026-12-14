// Package jobs is the registry behind GET /api/v1/jobs (docs/ROADMAP.md follow-ups): work that outlives one request
// gets an id, a state, progress, a message and an audit trail, instead of a goroutine whose outcome only a log line
// remembers. The jobs table has existed since 0001; this package is the runner the API was missing.
package jobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// State is the lifecycle of one job.
type State string

const (
	Queued    State = "queued"
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

// Terminal reports whether no further transition is possible.
func (s State) Terminal() bool { return s == Succeeded || s == Failed || s == Cancelled }

// Valid reports whether s is a state the table accepts.
func (s State) Valid() bool {
	switch s {
	case Queued, Running, Succeeded, Failed, Cancelled:
		return true
	}
	return false
}

// Job is one unit of work (the shape GET /jobs returns).
type Job struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Actor      string          `json:"actor"`
	State      State           `json:"state"`
	Params     json.RawMessage `json:"params,omitempty"`
	Progress   float64         `json:"progress"`
	Message    string          `json:"message,omitempty"`
	Error      string          `json:"error,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	StartedAt  *time.Time      `json:"startedAt,omitempty"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

// Errors returned to the API layer.
var (
	ErrNotFound       = errors.New("jobs: job not found")
	ErrNotCancellable = errors.New("jobs: the job already finished")
)

// Reporter lets a job publish progress (0..1) and a short human message. The runner writes them to the row, so a
// second daemon process or a reloaded page sees the same number.
type Reporter func(progress float64, message string)

// Service owns the registry and the goroutines behind it.
type Service struct {
	DB  *sql.DB
	Log *slog.Logger
	Now func() time.Time
	// OnEvent receives every state change — queued, running, a progress report, a final state — so one WebSocket can
	// follow the registry without polling (GET /ws/events, docs/ROADMAP.md A-20). It must not block: the events hub
	// drops for a slow reader.
	OnEvent func(Job)

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

// emit hands the current view of a job to the listener, if any. The job is a copy: the runner keeps changing its own.
func (s *Service) emit(job Job) {
	if s.OnEvent != nil {
		s.OnEvent(job)
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Start records the job as queued and runs fn in the background. The returned Job is the queued row; use Get to
// follow it. fn runs with a context that Cancel cancels, and must treat its own errors as the job's failure.
func (s *Service) Start(ctx context.Context, kind, actor string, params any, fn func(context.Context, Reporter) error) (Job, error) {
	if s.DB == nil {
		return Job{}, fmt.Errorf("jobs: no database")
	}
	if strings.TrimSpace(kind) == "" || fn == nil {
		return Job{}, fmt.Errorf("jobs: a job needs a kind and a function")
	}
	raw, err := marshalParams(params)
	if err != nil {
		return Job{}, err
	}
	job := Job{ID: newID(), Kind: kind, Actor: actor, State: Queued, Params: raw, CreatedAt: s.now()}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO jobs(id, kind, actor, state, params, progress, created_at)
		VALUES(?,?,?,?,?,0,?)`, job.ID, job.Kind, job.Actor, string(job.State), nullable(raw), job.CreatedAt.UnixMilli()); err != nil {
		return Job{}, err
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	if s.cancels == nil {
		s.cancels = map[string]context.CancelFunc{}
	}
	s.cancels[job.ID] = cancel
	s.mu.Unlock()
	s.emit(job)
	go s.run(runCtx, cancel, job, fn)
	return job, nil
}

func (s *Service) run(ctx context.Context, cancel context.CancelFunc, job Job, fn func(context.Context, Reporter) error) {
	defer cancel()
	started := s.now()
	if _, err := s.DB.ExecContext(ctx, `UPDATE jobs SET state=?, started_at=? WHERE id=? AND state=?`,
		string(Running), started.UnixMilli(), job.ID, string(Queued)); err != nil {
		s.log().Warn("job start failed", "id", job.ID, "err", err)
	}
	job.State = Running
	job.StartedAt = &started
	s.emit(job)
	lastMessage := ""
	report := func(progress float64, message string) {
		if progress < 0 {
			progress = 0
		}
		if progress > 1 {
			progress = 1
		}
		if message != "" {
			lastMessage = message
		}
		_, _ = s.DB.ExecContext(ctx, `UPDATE jobs SET progress=?, message=? WHERE id=?`, progress, message, job.ID)
		job.Progress, job.Message = progress, lastMessage
		s.emit(job)
	}
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("jobs: panic: %v", r)
			}
		}()
		return fn(ctx, report)
	}()

	s.mu.Lock()
	delete(s.cancels, job.ID)
	s.mu.Unlock()

	finished := s.now()
	state, msg, detail := Succeeded, lastMessage, ""
	if msg == "" {
		msg = "done"
	}
	switch {
	case err != nil && (errors.Is(err, context.Canceled) || ctx.Err() != nil):
		state, msg, detail = Cancelled, "cancelled", ""
	case err != nil:
		state, msg, detail = Failed, "failed", err.Error()
	}
	// Only a success parks the bar at 1: a failed or cancelled job keeps the progress it reached, which is the number
	// an operator reads to see where it stopped.
	var uerr error
	if state == Succeeded {
		_, uerr = s.DB.ExecContext(context.WithoutCancel(ctx),
			`UPDATE jobs SET state=?, message=?, error=?, progress=1, finished_at=? WHERE id=?`,
			string(state), msg, nullableText(detail), finished.UnixMilli(), job.ID)
	} else {
		_, uerr = s.DB.ExecContext(context.WithoutCancel(ctx),
			`UPDATE jobs SET state=?, message=?, error=?, finished_at=? WHERE id=?`,
			string(state), msg, nullableText(detail), finished.UnixMilli(), job.ID)
	}
	if uerr != nil {
		s.log().Warn("job finish failed", "id", job.ID, "err", uerr)
	}
	if state == Failed {
		s.log().Warn("job failed", "id", job.ID, "kind", job.Kind, "err", err)
	}
	job.State, job.Message, job.Error, job.FinishedAt = state, msg, detail, &finished
	if state != Succeeded {
		job.Progress = 0 // the row keeps the progress it reached; the event reports the state, not a bar at 0
	}
	s.emit(job)
}

// Get returns one job.
func (s *Service) Get(ctx context.Context, id string) (Job, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT id, kind, actor, state, params, progress, COALESCE(message,''),
		COALESCE(error,''), created_at, started_at, finished_at FROM jobs WHERE id=?`, id)
	job, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return job, err
}

// List returns the newest jobs first, optionally filtered by state, capped at limit (default 50, maximum 200).
func (s *Service) List(ctx context.Context, state string, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := `SELECT id, kind, actor, state, params, progress, COALESCE(message,''), COALESCE(error,''),
		created_at, started_at, finished_at FROM jobs`
	var args []any
	if state != "" {
		if !State(state).Valid() {
			return nil, fmt.Errorf("jobs: unknown state %q", state)
		}
		q += ` WHERE state=?`
		args = append(args, state)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Job, 0, limit)
	for rows.Next() {
		job, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// Cancel stops a running job (its context is cancelled and the row becomes `cancelled`) or marks a queued one
// cancelled. A finished job cannot be cancelled.
func (s *Service) Cancel(ctx context.Context, id string) (Job, error) {
	job, err := s.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if job.State.Terminal() {
		return job, ErrNotCancellable
	}
	s.mu.Lock()
	cancel := s.cancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel() // the runner writes the terminal row
	}
	if job.State == Queued {
		if _, err := s.DB.ExecContext(ctx, `UPDATE jobs SET state=?, message='cancelled', finished_at=? WHERE id=? AND state=?`,
			string(Cancelled), s.now().UnixMilli(), id, string(Queued)); err != nil {
			return Job{}, err
		}
	}
	return s.Get(ctx, id)
}

// Prune keeps the registry bounded: finished jobs older than keep are deleted. A running job is never touched.
func (s *Service) Prune(ctx context.Context, keep time.Duration) (int64, error) {
	if keep <= 0 {
		keep = 168 * time.Hour
	}
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM jobs WHERE state IN ('succeeded','failed','cancelled') AND COALESCE(finished_at, created_at) < ?`,
		s.now().Add(-keep).UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Job, error) {
	var (
		job               Job
		state             string
		params            sql.NullString
		created           int64
		started, finished sql.NullInt64
	)
	if err := row.Scan(&job.ID, &job.Kind, &job.Actor, &state, &params, &job.Progress, &job.Message, &job.Error,
		&created, &started, &finished); err != nil {
		return Job{}, err
	}
	job.State = State(state)
	if params.Valid && params.String != "" {
		job.Params = json.RawMessage(params.String)
	}
	job.CreatedAt = time.UnixMilli(created)
	if started.Valid {
		t := time.UnixMilli(started.Int64)
		job.StartedAt = &t
	}
	if finished.Valid {
		t := time.UnixMilli(finished.Int64)
		job.FinishedAt = &t
	}
	return job, nil
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(params)
}

func nullable(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
