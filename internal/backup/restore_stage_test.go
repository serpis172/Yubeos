package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func TestStageRefusesBadUploadsAndQueuesAGoodOne(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `"before"`) // settings.value is JSON
	archive := exportTo(t, d, "")
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Stage(nil, dir, latest(t)); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("empty upload: %v", err)
	}
	if _, err := Stage([]byte("not a tar.gz"), dir, latest(t)); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("garbage upload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, PendingName)); !os.IsNotExist(err) {
		t.Fatal("a refused upload must not be queued")
	}
	if _, err := Stage(data, dir, latest(t)-1); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("newer schema: %v", err)
	}

	manifest, err := Stage(data, dir, latest(t))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if manifest.SchemaVersion != latest(t) || manifest.Format != Format {
		t.Fatalf("manifest = %+v", manifest)
	}
	info, err := os.Stat(filepath.Join(dir, PendingName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("queued archive mode = %v", info.Mode().Perm())
	}
}

func TestApplyPendingReplacesTheDatabaseOnStart(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `"before"`)
	data, err := os.ReadFile(exportTo(t, d, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Stage(data, dir, latest(t)); err != nil {
		t.Fatal(err)
	}
	// What the archive holds is "before"; the live database moves on after the export.
	if _, err := d.Exec(`UPDATE settings SET value='"after"' WHERE key='test'`); err != nil {
		t.Fatal(err)
	}

	when := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	res, applied, err := ApplyPending(dir, "", latest(t), when)
	if err != nil || !applied {
		t.Fatalf("apply = %v/%v", applied, err)
	}
	if res.PreRestoreBackup == "" {
		t.Fatal("no pre-restore copy")
	}
	if _, err := os.Stat(res.PreRestoreBackup); err != nil {
		t.Fatalf("pre-restore copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, PendingName)); !os.IsNotExist(err) {
		t.Fatal("the applied archive must leave the pending slot")
	}
	if _, err := os.Stat(filepath.Join(dir, PendingName+".applied-"+when.Format("20060102-150405"))); err != nil {
		t.Fatalf("applied archive: %v", err)
	}

	probe, err := db.OpenReadOnly(context.Background(), filepath.Join(dir, DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	var v string
	if err := probe.QueryRow(`SELECT value FROM settings WHERE key='test'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != `"before"` {
		t.Fatalf("restored value = %q", v)
	}
}

func TestApplyPendingIsANoopWithoutAnArchive(t *testing.T) {
	dir, _ := newState(t)
	if _, applied, err := ApplyPending(dir, "", latest(t), time.Now()); applied || err != nil {
		t.Fatalf("apply = %v/%v", applied, err)
	}
}
