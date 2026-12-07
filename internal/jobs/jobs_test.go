package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func newService(t *testing.T) *Service {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &Service{DB: d.DB, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func waitTerminal(t *testing.T, s *Service, id string) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := s.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State.Terminal() {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return Job{}
}

func TestJobRunsReportsAndSucceeds(t *testing.T) {
	s := newService(t)
	var sawProgress atomic.Bool
	job, err := s.Start(context.Background(), "storage.snapshot.policy", "alice", map[string]any{"dataset": "tank/media"},
		func(ctx context.Context, report Reporter) error {
			report(0.5, "halfway")
			sawProgress.Store(true)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if job.State != Queued || job.ID == "" {
		t.Fatalf("queued job = %+v", job)
	}
	done := waitTerminal(t, s, job.ID)
	if done.State != Succeeded || done.Progress != 1 || done.Message != "halfway" {
		t.Fatalf("finished = %+v", done)
	}
	if done.StartedAt == nil || done.FinishedAt == nil || done.Actor != "alice" || done.Kind != "storage.snapshot.policy" {
		t.Fatalf("metadata = %+v", done)
	}
	if string(done.Params) != `{"dataset":"tank/media"}` {
		t.Fatalf("params = %s", done.Params)
	}
	if !sawProgress.Load() {
		t.Fatal("the reporter never ran")
	}
}

func TestJobFailureKeepsTheError(t *testing.T) {
	s := newService(t)
	job, err := s.Start(context.Background(), "storage.snapshot.policy", "alice", nil,
		func(context.Context, Reporter) error { return errors.New("zfs refused") })
	if err != nil {
		t.Fatal(err)
	}
	done := waitTerminal(t, s, job.ID)
	if done.State != Failed || done.Error != "zfs refused" || done.Message != "failed" {
		t.Fatalf("failed = %+v", done)
	}
}

func TestCancelStopsARunningJob(t *testing.T) {
	s := newService(t)
	started := make(chan struct{})
	job, err := s.Start(context.Background(), "storage.snapshot.policy", "alice", nil,
		func(ctx context.Context, _ Reporter) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	done := waitTerminal(t, s, job.ID)
	if done.State != Cancelled {
		t.Fatalf("cancelled = %+v", done)
	}
	if _, err := s.Cancel(context.Background(), job.ID); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("second cancel = %v", err)
	}
}

func TestCancelQueuedJobMarksItCancelled(t *testing.T) {
	s := newService(t)
	release := make(chan struct{})
	// A job whose function blocks: cancel arrives while the row is still queued/running.
	job, err := s.Start(context.Background(), "storage.snapshot.policy", "alice", nil,
		func(ctx context.Context, _ Reporter) error { <-release; return ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	done := waitTerminal(t, s, job.ID)
	if done.State != Cancelled {
		t.Fatalf("state = %s", done.State)
	}
}

func TestListNewestFirstAndFiltered(t *testing.T) {
	s := newService(t)
	base := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	clock := base
	s.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	first, err := s.Start(context.Background(), "a", "alice", nil, func(context.Context, Reporter) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, s, first.ID)
	second, err := s.Start(context.Background(), "b", "bob", nil, func(context.Context, Reporter) error {
		return errors.New("nope")
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, s, second.ID)

	all, err := s.List(context.Background(), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != second.ID {
		t.Fatalf("list = %+v", all)
	}
	failed, err := s.List(context.Background(), string(Failed), 10)
	if err != nil || len(failed) != 1 || failed[0].Kind != "b" {
		t.Fatalf("failed filter = %+v / %v", failed, err)
	}
	if _, err := s.List(context.Background(), "bogus", 10); err == nil {
		t.Fatal("an unknown state must be refused")
	}
	if _, err := s.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing = %v", err)
	}
	if n, err := s.Prune(context.Background(), time.Nanosecond); err != nil || n != 2 {
		t.Fatalf("prune = %d / %v", n, err)
	}
}
