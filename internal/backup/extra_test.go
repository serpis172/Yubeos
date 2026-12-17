package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/jobs"
)

func newScheduler(t *testing.T, keep int) (*Scheduler, string) {
	t.Helper()
	dir, d := newState(t)
	seed(t, d, `{}`)
	cfg := filepath.Join(t.TempDir(), ConfigName)
	if err := os.WriteFile(cfg, []byte("server:\n  exposure: lan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	return &Scheduler{DB: d, Dir: filepath.Join(dir, "backups"), ConfigPath: cfg, AppVersion: "test",
		Keep: keep, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}, dir
}

func TestSchedulerWritePruneLatest(t *testing.T) {
	s, _ := newScheduler(t, 2)
	if _, err := s.Write(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// Two runs in the same second write the same name and replace it; use distinct times for the rest.
	when := []time.Time{
		time.Date(2026, 12, 17, 12, 0, 1, 0, time.UTC),
		time.Date(2026, 12, 17, 12, 0, 2, 0, time.UTC),
		time.Date(2026, 12, 17, 12, 0, 3, 0, time.UTC),
	}
	for _, at := range when {
		p, err := s.Write(at)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("archive %s mode = %v (%v)", p, st.Mode().Perm(), err)
		}
	}
	// A file that is not a scheduler archive is left alone by Prune.
	if err := os.WriteFile(filepath.Join(s.Dir, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := Prune(s.Dir, 2)
	if err != nil || removed == 0 {
		t.Fatalf("Prune = %d, %v", removed, err)
	}
	entries, _ := os.ReadDir(s.Dir)
	var archives []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tar.gz") {
			archives = append(archives, e.Name())
		}
	}
	if len(archives) != 2 || archives[0] != SchedulePrefix+"20261217-120002.tar.gz" || archives[1] != SchedulePrefix+"20261217-120003.tar.gz" {
		t.Fatalf("archives after prune = %v", archives)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "notes.txt")); err != nil {
		t.Fatal("Prune removed a file that is not a scheduler archive")
	}
	if n, err := Prune(filepath.Join(t.TempDir(), "missing"), 2); n != 0 || err != nil {
		t.Fatalf("Prune missing dir = %d %v", n, err)
	}
	if n, err := Prune(s.Dir, 0); n != 0 || err != nil {
		t.Fatalf("Prune keep=0 = %d %v", n, err)
	}
	at, ok := Latest(s.Dir)
	if !ok || !at.Equal(time.Date(2026, 12, 17, 12, 0, 3, 0, time.UTC)) {
		t.Fatalf("Latest = %v ok=%v", at, ok)
	}
	if _, ok := Latest(filepath.Join(t.TempDir(), "missing")); ok {
		t.Fatal("Latest on a missing directory must report false")
	}
}

func TestSchedulerStartAndRun(t *testing.T) {
	ctx := context.Background()
	s, _ := newScheduler(t, 1)
	// Without DB or directory Start refuses to pretend it wrote a backup.
	if _, err := (&Scheduler{}).Start(ctx, "scheduler"); err == nil {
		t.Fatal("Start without a state directory must fail")
	}
	// Synchronous run when no job registry is wired.
	job, err := s.Start(ctx, "scheduler")
	if err != nil || job.ID != "" {
		t.Fatalf("sync Start = %+v, %v", job, err)
	}
	if _, ok := Latest(s.Dir); !ok {
		t.Fatal("Start did not write an archive")
	}
	// With the registry the run is a job that finishes successfully.
	registry := &jobs.Service{DB: s.DB.DB, Log: s.Log}
	s.Jobs = registry
	job, err = s.Start(ctx, "scheduler")
	if err != nil || job.ID == "" {
		t.Fatalf("job Start = %+v, %v", job, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := registry.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State.Terminal() {
			if got.State != jobs.Succeeded {
				t.Fatalf("backup job = %s (%s)", got.State, got.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backup job never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Run ticks and stops when the context is cancelled; a zero interval returns at once.
	(&Scheduler{}).Run(ctx)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.Jobs = nil
	s.Every = 15 * time.Millisecond
	go func() {
		defer close(done)
		s.Run(runCtx)
	}()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}

func TestStageAndCopyErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Stage(nil, dir, 1); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("empty upload = %v, want ErrInvalidArchive", err)
	}
	if _, err := Stage([]byte("x"), "", 1); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("missing state dir = %v, want ErrInvalidArchive", err)
	}
	if _, err := Stage([]byte("not a tar.gz"), dir, 1); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("garbage upload = %v, want ErrInvalidArchive", err)
	}
	// mkdir failure: a file where the state directory should be.
	file := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Stage([]byte("x"), file, 1); !errors.Is(err, ErrInvalidArchive) && !errors.Is(err, fs.ErrExist) && err == nil {
		t.Fatal("Stage with a file as state dir must fail")
	}
	if _, err := Restore(file, Options{StateDir: ""}); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("Restore without state dir = %v", err)
	}
	if _, err := Restore(file, Options{StateDir: dir, RestoreConfig: true}); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("Restore --restore-config without config path = %v", err)
	}

	if err := copyFile(filepath.Join(t.TempDir(), "missing"), filepath.Join(dir, "out"), 0o600); err == nil {
		t.Fatal("copyFile with a missing source must fail")
	}
	if err := copyFile(file, filepath.Join(dir, "missing", "out"), 0o600); err == nil {
		t.Fatal("copyFile into a missing directory must fail")
	}
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")
	if err := copyFile(src, dst, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "hello" {
		t.Fatalf("copyFile content = %q", b)
	}
}
