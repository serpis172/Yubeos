package backup

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/jobs"
)

// SchedulePrefix names the archives the scheduler writes (<state-dir>/backups/yubeos-<stamp>.tar.gz).
const SchedulePrefix = "yubeos-"

// Scheduler writes the state export on a timer and keeps the newest archives. It runs in yubeosd, next to the job
// registry: every run is a job, so the tray can show it instead of a log line nobody reads.
//
// The archives go under the state directory on purpose. A backup next to the database shares its fate, so an
// operator who wants a second copy still copies `<state-dir>/backups` elsewhere; the scheduled run is the safety net
// against a bad upgrade or a deleted row, not a disaster-recovery plan.
type Scheduler struct {
	DB         *db.DB
	Dir        string // <state-dir>/backups
	ConfigPath string
	AppVersion string
	Every      time.Duration // 0 disables the timer (a manual run still works)
	Keep       int
	Jobs       *jobs.Service
	Log        *slog.Logger
	Now        func() time.Time
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scheduler) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Run ticks until ctx is cancelled. The first run happens one interval after the start, so a daemon that restarts
// often does not write a backup on every boot.
func (s *Scheduler) Run(ctx context.Context) {
	if s.Every <= 0 || s.DB == nil || s.Dir == "" {
		return
	}
	t := time.NewTicker(s.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.Start(ctx, "scheduler"); err != nil {
				s.log().Warn("scheduled backup not started", "err", err)
			}
		}
	}
}

// Start runs one backup now, as a job when the registry is available. It returns the job so the API can answer with
// its id; without a registry the backup runs synchronously and the returned job is zero.
func (s *Scheduler) Start(ctx context.Context, actor string) (jobs.Job, error) {
	if s.DB == nil || s.Dir == "" {
		return jobs.Job{}, fmt.Errorf("backup: no state directory")
	}
	run := func(ctx context.Context, report jobs.Reporter) error {
		report(0.1, "writing the archive")
		path, err := s.Write(s.now())
		if err != nil {
			return err
		}
		report(0.9, "pruning old archives")
		if removed, err := Prune(s.Dir, s.Keep); err != nil {
			// A failed prune must not mark the backup failed: the archive is written and usable.
			s.log().Warn("backup prune failed", "err", err)
		} else if removed > 0 {
			s.log().Info("old backups removed", "count", removed)
		}
		s.log().Info("backup written", "path", path)
		return nil
	}
	if s.Jobs == nil {
		return jobs.Job{}, run(ctx, func(float64, string) {})
	}
	return s.Jobs.Start(ctx, "backup", actor, map[string]any{"dir": s.Dir, "keep": s.Keep}, run)
}

// Write exports the state into a new archive named after now, and returns its path. The archive is written to a
// temporary file first, so a failed export never leaves a truncated file that looks like a backup.
func (s *Scheduler) Write(now time.Time) (string, error) {
	if s.DB == nil || s.Dir == "" {
		return "", fmt.Errorf("backup: no state directory")
	}
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(s.Dir, ".partial-*.tar.gz")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after the rename
	defer tmp.Close()
	if err := Export(context.Background(), s.DB, s.ConfigPath, s.AppVersion, now, tmp); err != nil {
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	final := filepath.Join(s.Dir, SchedulePrefix+now.UTC().Format("20060102-150405")+".tar.gz")
	if err := os.Rename(name, final); err != nil {
		return "", err
	}
	return final, nil
}

// Prune keeps the newest keep archives written by the scheduler and deletes the rest. A file that is not a scheduler
// archive is left alone: the directory may hold a copy the operator put there.
func Prune(dir string, keep int) (int, error) {
	if keep < 1 {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), SchedulePrefix) || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names))) // the stamp is zero-padded: name order is time order
	removed := 0
	for _, name := range names[min(keep, len(names)):] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Latest reports when the newest scheduler archive was written. The staleness rule uses it: an installation without
// an archive is new, not broken.
func Latest(dir string) (time.Time, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, false
	}
	var newest time.Time
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, SchedulePrefix) || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(name, SchedulePrefix), ".tar.gz")
		at, err := time.ParseInLocation("20060102-150405", stamp, time.UTC)
		if err != nil {
			continue
		}
		if at.After(newest) {
			newest = at
		}
	}
	return newest, !newest.IsZero()
}
