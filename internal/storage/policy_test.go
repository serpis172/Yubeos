package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func snap(dataset, short string, at time.Time) Snapshot {
	return Snapshot{Name: dataset + "@" + short, Dataset: dataset, Short: short, Creation: at.Unix()}
}

func TestValidatePolicy(t *testing.T) {
	if _, err := ValidatePolicy(Policy{Dataset: "tank/media", Hourly: 24, Daily: 7, Weekly: 4}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Policy{
		{Dataset: "tank/../x", Daily: 1},
		{Dataset: "tank/media", Daily: -1},
		{Dataset: "tank/media", Daily: 169},
		{Dataset: "tank/media"},
	} {
		if _, err := ValidatePolicy(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestPlanPolicyKeepsTheNewestAndNeverTouchesManualSnapshots(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 30, 0, 0, time.UTC)
	policy := Policy{Dataset: "tank/media", Hourly: 3}
	var existing []Snapshot
	for i := 8; i <= 11; i++ { // four hourly buckets, 08:00 .. 11:00; the 12:00 bucket is the one to take
		existing = append(existing, snap("tank/media", "yubeos-auto-hourly-20261206T"+itoa(2, i), now.Add(-time.Duration(11-i)*time.Hour)))
	}
	existing = append(existing, snap("tank/media", "manual-before-upgrade", now.Add(-48*time.Hour)))

	plan := PlanPolicy(policy, FreqHourly, existing, now)
	if plan.Create != "tank/media@yubeos-auto-hourly-20261206T12" {
		t.Fatalf("create = %q", plan.Create)
	}
	// Keep 3 including the one about to be taken: the two oldest automatic snapshots go, oldest first.
	if len(plan.Destroy) != 2 || plan.Destroy[0] != "tank/media@yubeos-auto-hourly-20261206T09" ||
		plan.Destroy[1] != "tank/media@yubeos-auto-hourly-20261206T08" {
		t.Fatalf("destroy = %v", plan.Destroy)
	}
	for _, d := range plan.Destroy {
		if d == "tank/media@manual-before-upgrade" {
			t.Fatal("a policy pruned a manual snapshot")
		}
	}

	// The same bucket twice: no second snapshot, only the pruning.
	existing = append(existing, snap("tank/media", "yubeos-auto-hourly-20261206T12", now))
	again := PlanPolicy(policy, FreqHourly, existing, now)
	if again.Create != "" || len(again.Destroy) != 2 {
		t.Fatalf("second plan = %+v", again)
	}
}

func TestPlanPolicyWithNothingToKeep(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if plan := PlanPolicy(Policy{Dataset: "tank/media", Daily: 0}, FreqDaily, nil, now); plan.Create != "" || len(plan.Destroy) != 0 {
		t.Fatalf("a disabled frequency planned something: %+v", plan)
	}
	weekly := PlanPolicy(Policy{Dataset: "tank/media", Weekly: 1}, FreqWeekly, nil, now)
	if weekly.Create != "tank/media@yubeos-auto-weekly-2026W49" {
		t.Fatalf("weekly bucket = %q", weekly.Create)
	}
}

func itoa(width, v int) string {
	s := ""
	for v > 0 {
		s = string(rune('0'+v%10)) + s
		v /= 10
	}
	for len(s) < width {
		s = "0" + s
	}
	return s
}

func TestApplyPolicyOnTheMock(t *testing.T) {
	ctx := context.Background()
	svc := &Service{B: NewMock()}
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	policy := Policy{Dataset: "tank/media", Hourly: 2}

	created, pruned, err := svc.ApplyPolicy(ctx, policy, base)
	if err != nil || created != 1 || pruned != 0 {
		t.Fatalf("first run = %d/%d, %v", created, pruned, err)
	}
	if created, pruned, err = svc.ApplyPolicy(ctx, policy, base); err != nil || created != 0 || pruned != 0 {
		t.Fatalf("same bucket = %d/%d, %v", created, pruned, err)
	}
	// Two buckets are the whole retention: the third hour fits, the fourth prunes the oldest.
	if created, pruned, err = svc.ApplyPolicy(ctx, policy, base.Add(2*time.Hour)); err != nil || created != 1 || pruned != 0 {
		t.Fatalf("third run = %d/%d, %v", created, pruned, err)
	}
	if created, pruned, err = svc.ApplyPolicy(ctx, policy, base.Add(3*time.Hour)); err != nil || created != 1 || pruned != 1 {
		t.Fatalf("fourth run = %d/%d, %v", created, pruned, err)
	}
	snaps, _ := svc.Snapshots(ctx, "tank/media")
	if len(snaps) != 2 {
		t.Fatalf("snapshots = %+v", snaps)
	}
}

func TestPolicyStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	svc := &Service{B: NewMock(), Policies: PolicyDB{SQL: d.DB}}

	if _, err := svc.SetPolicy(ctx, Policy{Dataset: "tank/../x", Daily: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid dataset = %v", err)
	}
	pol, err := svc.SetPolicy(ctx, Policy{Dataset: "tank/media", Hourly: 24, Daily: 7})
	if err != nil || pol.Hourly != 24 || pol.Daily != 7 {
		t.Fatalf("set = %+v, %v", pol, err)
	}
	items, err := svc.SnapshotPolicies(ctx)
	if err != nil || len(items) != 1 || items[0].Dataset != "tank/media" {
		t.Fatalf("list = %+v, %v", items, err)
	}
	if err := svc.DeletePolicy(ctx, "tank/media"); err != nil {
		t.Fatal(err)
	}
	if items, _ := svc.SnapshotPolicies(ctx); len(items) != 0 {
		t.Fatalf("after delete = %+v", items)
	}
	if err := svc.DeletePolicy(ctx, "tank/media"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}
