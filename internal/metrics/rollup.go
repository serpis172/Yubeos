package metrics

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"time"
)

const rollupKeep = 30 * 24 * time.Hour

// Rollup keeps one row per series and minute (min/avg/max/n) in SQLite (table metrics_rollup, migration 0004)
// for 30 days, so the dashboard can show 24h/7d/30d beyond the one-hour in-memory ring.
type Rollup struct {
	db  *sql.DB
	log *slog.Logger
	now func() time.Time
}

func NewRollup(db *sql.DB, log *slog.Logger, now func() time.Time) *Rollup {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Rollup{db: db, log: log, now: now}
}

// Run folds the store into minute rows once per minute until ctx ends.
func (r *Rollup) Run(ctx context.Context, s *Store) {
	// wake up two seconds after every minute boundary, so the minute that just ended is complete
	next := func() time.Duration {
		n := r.now()
		return n.Truncate(time.Minute).Add(time.Minute + 2*time.Second).Sub(n)
	}
	t := time.NewTimer(next())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			t.Reset(next())
			if err := r.Flush(ctx, s); err != nil {
				r.log.Warn("metrics rollup failed", "err", err)
			}
		}
	}
}

// Flush aggregates the last completed minute of every series and prunes rows older than 30 days.
func (r *Rollup) Flush(ctx context.Context, s *Store) error {
	end := r.now().Truncate(time.Minute) // exclusive: the minute in progress is not written yet
	start := end.Add(-time.Minute)
	keys := s.Keys(nil)
	data := s.History(keys, 3*time.Minute, 0)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	st, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO metrics_rollup(series, ts, min, avg, max, n) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	for _, k := range keys {
		p := data[k]
		var n int
		var sum, lo, hi float64
		for i, ts := range p.T {
			if ts < start.UnixMilli() || ts >= end.UnixMilli() {
				continue
			}
			v := p.V[i]
			if n == 0 || v < lo {
				lo = v
			}
			if n == 0 || v > hi {
				hi = v
			}
			sum += v
			n++
		}
		if n == 0 {
			continue
		}
		if _, err := st.ExecContext(ctx, k, start.UnixMilli(), lo, sum/float64(n), hi, n); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM metrics_rollup WHERE ts < ?`, end.Add(-rollupKeep).UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// History returns the average per step bucket (never finer than one minute) of the given series keys.
func (r *Rollup) History(ctx context.Context, keys []string, from, to time.Time, step time.Duration) (map[string]Points, error) {
	out := map[string]Points{}
	if len(keys) == 0 {
		return out, nil
	}
	if step < time.Minute {
		step = time.Minute
	}
	ms := step.Milliseconds()
	args := []any{ms, ms}
	conds := make([]string, 0, len(keys))
	for _, k := range keys {
		conds = append(conds, `series = ?`)
		args = append(args, k)
	}
	args = append(args, from.UnixMilli(), to.UnixMilli())
	rows, err := r.db.QueryContext(ctx, `SELECT series, ts/?*? AS b, SUM(avg*n)/SUM(n) FROM metrics_rollup WHERE (`+
		strings.Join(conds, " OR ")+`) AND ts >= ? AND ts < ? GROUP BY series, b ORDER BY series, b`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var b int64
		var v float64
		if err := rows.Scan(&key, &b, &v); err != nil {
			return nil, err
		}
		p := out[key]
		if p.T == nil {
			p = Points{T: []int64{}, V: []float64{}}
		}
		p.T, p.V = append(p.T, b), append(p.V, v)
		out[key] = p
	}
	return out, rows.Err()
}
