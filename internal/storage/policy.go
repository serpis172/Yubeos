package storage

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
)

// Snapshot policies (docs/ROADMAP.md Item 6): how many automatic snapshots to keep per dataset and frequency. The
// planner is pure — same snapshots and clock, same plan — so the runner can be tested without ZFS.
const (
	MaxKeepPerFrequency = 168
	FreqHourly          = "hourly"
	FreqDaily           = "daily"
	FreqWeekly          = "weekly"
)

// Policy is one dataset's retention. A zero frequency keeps nothing at that frequency.
type Policy struct {
	Dataset string `json:"dataset"`
	Hourly  int    `json:"hourly"`
	Daily   int    `json:"daily"`
	Weekly  int    `json:"weekly"`
}

// Frequencies returns the (name, keep) pairs that are active.
func (p Policy) Frequencies() []struct {
	Name string
	Keep int
} {
	out := []struct {
		Name string
		Keep int
	}{}
	for _, f := range []struct {
		Name string
		Keep int
	}{{FreqHourly, p.Hourly}, {FreqDaily, p.Daily}, {FreqWeekly, p.Weekly}} {
		if f.Keep > 0 {
			out = append(out, f)
		}
	}
	return out
}

// ValidatePolicy normalises the dataset name and bounds every count.
func ValidatePolicy(p Policy) (Policy, error) {
	name, err := NormalizeDatasetName(p.Dataset)
	if err != nil {
		return Policy{}, err
	}
	p.Dataset = name
	for _, v := range []int{p.Hourly, p.Daily, p.Weekly} {
		if v < 0 || v > MaxKeepPerFrequency {
			return Policy{}, fmt.Errorf("%w: a retention is between 0 and %d snapshots", ErrInvalid, MaxKeepPerFrequency)
		}
	}
	if p.Hourly == 0 && p.Daily == 0 && p.Weekly == 0 {
		return Policy{}, fmt.Errorf("%w: keep at least one snapshot at one frequency (or delete the policy)", ErrInvalid)
	}
	return p, nil
}

// PolicyPlan is what one frequency needs: at most one snapshot to take and the automatic ones to forget.
type PolicyPlan struct {
	Frequency string   `json:"frequency"`
	Keep      int      `json:"keep"`
	Create    string   `json:"create,omitempty"`  // full dataset@snapshot, "" when the bucket already exists
	Destroy   []string `json:"destroy,omitempty"` // full dataset@snapshot, oldest first
}

func autoPrefix(freq string) string { return "yubeos-auto-" + freq + "-" }

// policyStamp is the bucket name for a frequency: one snapshot per hour, per day, or per ISO week.
func policyStamp(freq string, now time.Time) string {
	t := now.UTC()
	switch freq {
	case FreqHourly:
		return t.Format("20060102T15")
	case FreqWeekly:
		y, w := t.ISOWeek()
		return fmt.Sprintf("%dW%02d", y, w)
	default:
		return t.Format("20060102")
	}
}

// PlanPolicy decides what one dataset needs for one frequency. Only snapshots whose name starts with
// yubeos-auto-<freq>- are considered: a manual snapshot is never pruned by a policy.
func PlanPolicy(policy Policy, freq string, existing []Snapshot, now time.Time) PolicyPlan {
	plan := PolicyPlan{Frequency: freq, Keep: keepFor(policy, freq)}
	if plan.Keep <= 0 {
		return plan
	}
	prefix := autoPrefix(freq)
	mine := make([]Snapshot, 0, len(existing))
	for _, s := range existing {
		if strings.HasPrefix(s.Short, prefix) {
			mine = append(mine, s)
		}
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].Creation > mine[j].Creation })
	want := prefix + policyStamp(freq, now)
	have := false
	for _, s := range mine {
		if s.Short == want {
			have = true
			break
		}
	}
	if !have {
		plan.Create = policy.Dataset + "@" + want
		mine = append([]Snapshot{{Name: plan.Create, Dataset: policy.Dataset, Short: want, Creation: now.Unix()}}, mine...)
	}
	if len(mine) > plan.Keep {
		for _, s := range mine[plan.Keep:] {
			plan.Destroy = append(plan.Destroy, s.Name)
		}
	}
	return plan
}

func keepFor(p Policy, freq string) int {
	switch freq {
	case FreqHourly:
		return p.Hourly
	case FreqWeekly:
		return p.Weekly
	default:
		return p.Daily
	}
}

// PolicyStore persists snapshot policies.
type PolicyStore interface {
	All(ctx context.Context) ([]Policy, error)
	Put(ctx context.Context, p Policy) (Policy, error)
	Delete(ctx context.Context, dataset string) error
}

// PolicyDB stores policies in SQLite (table snapshot_policies, migration 0014).
type PolicyDB struct{ SQL *sql.DB }

func (p PolicyDB) All(ctx context.Context) ([]Policy, error) {
	rows, err := p.SQL.QueryContext(ctx, `SELECT dataset, hourly, daily, weekly FROM snapshot_policies ORDER BY dataset`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Policy{}
	for rows.Next() {
		var pol Policy
		if err := rows.Scan(&pol.Dataset, &pol.Hourly, &pol.Daily, &pol.Weekly); err != nil {
			return nil, err
		}
		out = append(out, pol)
	}
	return out, rows.Err()
}

func (p PolicyDB) Put(ctx context.Context, pol Policy) (Policy, error) {
	pol, err := ValidatePolicy(pol)
	if err != nil {
		return Policy{}, err
	}
	_, err = p.SQL.ExecContext(ctx,
		`INSERT INTO snapshot_policies(dataset, hourly, daily, weekly, updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(dataset) DO UPDATE SET hourly=excluded.hourly, daily=excluded.daily, weekly=excluded.weekly,
		 updated_at=excluded.updated_at`,
		pol.Dataset, pol.Hourly, pol.Daily, pol.Weekly, time.Now().UnixMilli())
	if err != nil {
		return Policy{}, err
	}
	return pol, nil
}

func (p PolicyDB) Delete(ctx context.Context, dataset string) error {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return err
	}
	res, err := p.SQL.ExecContext(ctx, `DELETE FROM snapshot_policies WHERE dataset=?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: no policy for %q", ErrNotFound, name)
	}
	return nil
}

// SnapshotPolicies lists the configured policies (empty when no store is wired).
func (s *Service) SnapshotPolicies(ctx context.Context) ([]Policy, error) {
	if s.Policies == nil {
		return []Policy{}, nil
	}
	return s.Policies.All(ctx)
}

// SetPolicy validates and stores one policy.
func (s *Service) SetPolicy(ctx context.Context, p Policy) (Policy, error) {
	if s.Policies == nil {
		return Policy{}, fmt.Errorf("%w: snapshot policies are not configured", ErrNotSupported)
	}
	if _, err := s.Snapshots(ctx, p.Dataset); err != nil {
		return Policy{}, err
	}
	return s.Policies.Put(ctx, p)
}

// DeletePolicy removes the policy; the snapshots it already took stay.
func (s *Service) DeletePolicy(ctx context.Context, dataset string) error {
	if s.Policies == nil {
		return fmt.Errorf("%w: snapshot policies are not configured", ErrNotSupported)
	}
	return s.Policies.Delete(ctx, dataset)
}

// ApplyPolicy takes the snapshot this period needs and prunes what the policy no longer keeps. It returns how many
// snapshots were created and destroyed.
func (s *Service) ApplyPolicy(ctx context.Context, p Policy, now time.Time) (created, pruned int, err error) {
	for _, f := range p.Frequencies() {
		snaps, err := s.Snapshots(ctx, p.Dataset)
		if err != nil {
			return created, pruned, err
		}
		plan := PlanPolicy(p, f.Name, snaps, now)
		if plan.Create != "" {
			short := plan.Create[strings.LastIndex(plan.Create, "@")+1:]
			if _, err := s.CreateSnapshot(ctx, p.Dataset, short, now); err != nil {
				return created, pruned, err
			}
			created++
		}
		for _, full := range plan.Destroy {
			short := full[strings.LastIndex(full, "@")+1:]
			if err := s.destroySnapshot(ctx, p.Dataset, short); err != nil {
				return created, pruned, err
			}
			pruned++
		}
	}
	return created, pruned, nil
}

// destroySnapshot is the unconfirmed path used by the runner and after a typed confirmation in DestroySnapshot.
func (s *Service) destroySnapshot(ctx context.Context, dataset, short string) error {
	return s.datasetWriter().DestroySnapshot(ctx, dataset, short)
}

// PolicyRunner applies every policy on a timer. An error on one dataset does not stop the others.
type PolicyRunner struct {
	Svc   *Service
	Every time.Duration
	Now   func() time.Time
	Log   *slog.Logger
}

// Run applies the policies once and then every Every (default one hour).
func (r *PolicyRunner) Run(ctx context.Context) {
	if r.Svc == nil {
		return
	}
	every := r.Every
	if every <= 0 {
		every = time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	r.once(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.once(ctx)
		}
	}
}

func (r *PolicyRunner) once(ctx context.Context) {
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	policies, err := r.Svc.SnapshotPolicies(ctx)
	if err != nil {
		log.Warn("snapshot policies could not be read", "err", err)
		return
	}
	for _, p := range policies {
		created, pruned, err := r.Svc.ApplyPolicy(ctx, p, now())
		if err != nil {
			log.Warn("snapshot policy failed", "dataset", p.Dataset, "err", err)
			continue
		}
		if created > 0 || pruned > 0 {
			log.Info("snapshot policy applied", "dataset", p.Dataset, "created", created, "pruned", pruned)
		}
	}
}
