package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func newState(t *testing.T) (string, *db.DB) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, DatabaseName), db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return dir, d
}

func seed(t *testing.T, d *db.DB, value string) {
	t.Helper()
	if _, err := d.Exec(`INSERT INTO settings(key, value, updated_at) VALUES('test', ?, 1)`, value); err != nil {
		t.Fatal(err)
	}
}

func readSetting(t *testing.T, d *db.DB) string {
	t.Helper()
	var v string
	if err := d.QueryRow(`SELECT value FROM settings WHERE key='test'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func exportTo(t *testing.T, d *db.DB, cfg string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Export(context.Background(), d, cfg, "test-1", time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), &buf); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func latest(t *testing.T) int {
	t.Helper()
	v, err := db.LatestMigration(db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestExportRestoreRoundTrip(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `{"theme":"dark"}`)
	archive := exportTo(t, d, "")
	d.Close()

	res, err := Restore(archive, Options{StateDir: dir, LatestSchema: latest(t)})
	if err != nil {
		t.Fatal(err)
	}
	if res.PreRestoreBackup == "" {
		t.Fatal("restore must keep a pre-restore copy of the database it replaces")
	}
	if len(res.Members) != 1 || res.Members[0] != DatabaseName {
		t.Fatalf("members = %v", res.Members)
	}

	restored, err := db.Open(context.Background(), filepath.Join(dir, DatabaseName), db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got := readSetting(t, restored); got != `{"theme":"dark"}` {
		t.Fatalf("setting = %s", got)
	}
}

func TestRestoreRefusesATamperedMember(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `{}`)
	d.Close()
	path := filepath.Join(t.TempDir(), "tampered.tar.gz")

	dbBytes := []byte("this is not the database that was checksummed")
	manifest := Manifest{Format: Format, CreatedAt: time.Now(), SchemaVersion: latest(t),
		Members: []Member{{Name: DatabaseName, Size: int64(len(dbBytes)), SHA256: strings.Repeat("0", 64)}}}
	writeArchive(t, path, manifest, map[string][]byte{DatabaseName: dbBytes})

	_, err := Restore(path, Options{StateDir: dir, LatestSchema: latest(t)})
	if !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("err = %v, want ErrInvalidArchive", err)
	}
}

func TestRestoreRefusesANewerSchema(t *testing.T) {
	dir, d := newState(t)
	dbDir := t.TempDir()
	copyPath := filepath.Join(dbDir, DatabaseName)
	if err := d.Backup(context.Background(), copyPath); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "newer.tar.gz")
	manifest := Manifest{Format: Format, CreatedAt: time.Now(), SchemaVersion: 9999,
		Members: []Member{{Name: DatabaseName, Size: int64(len(body)), SHA256: sha(body)}}}
	writeArchive(t, path, manifest, map[string][]byte{DatabaseName: body})

	_, err = Restore(path, Options{StateDir: dir, LatestSchema: latest(t)})
	if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("err = %v, want ErrNewerSchema", err)
	}
}

func TestRestoreRefusesWhileTheDaemonRuns(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `{}`)
	archive := exportTo(t, d, "")
	d.Close()

	_, err := Restore(archive, Options{StateDir: dir, LatestSchema: latest(t), DaemonRunning: func() bool { return true }})
	if !errors.Is(err, ErrDaemonRunning) {
		t.Fatalf("err = %v, want ErrDaemonRunning", err)
	}
}

func TestConfigIsArchivedAndRestoredOnlyOnRequest(t *testing.T) {
	dir, d := newState(t)
	seed(t, d, `{}`)
	cfg := filepath.Join(t.TempDir(), ConfigName)
	if err := os.WriteFile(cfg, []byte("server:\n  exposure: lan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := exportTo(t, d, cfg)
	d.Close()

	res, err := Restore(archive, Options{StateDir: dir, LatestSchema: latest(t), ConfigPath: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if res.ConfigSavedAs == "" || res.ConfigRestored != "" {
		t.Fatalf("a config is copied beside the live one unless asked: %+v", res)
	}
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), "exposure: lan") {
		t.Fatal("restore overwrote the live configuration without --restore-config")
	}

	res, err = Restore(archive, Options{StateDir: dir, LatestSchema: latest(t), ConfigPath: cfg, RestoreConfig: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ConfigRestored != cfg {
		t.Fatalf("config not restored: %+v", res)
	}
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), "exposure: lan") {
		t.Fatalf("restored config = %q", b)
	}
}

func TestExportRejectsUnknownMembers(t *testing.T) {
	dir, d := newState(t)
	d.Close()
	path := filepath.Join(t.TempDir(), "odd.tar.gz")
	manifest := Manifest{Format: Format, CreatedAt: time.Now(), SchemaVersion: latest(t),
		Members: []Member{{Name: DatabaseName, Size: 1, SHA256: sha([]byte("x"))}}}
	writeArchive(t, path, manifest, map[string][]byte{DatabaseName: []byte("x"), "credentials.db": []byte("secret")})

	if _, err := Restore(path, Options{StateDir: dir, LatestSchema: latest(t)}); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("err = %v, want ErrInvalidArchive", err)
	}
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// writeArchive builds an archive with an arbitrary manifest, which is how a hostile or out-of-date backup looks.
func writeArchive(t *testing.T, path string, manifest Manifest, members map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	mj, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeMember(tw, ManifestName, mj, time.Now()); err != nil {
		t.Fatal(err)
	}
	for name, body := range members {
		if err := writeMember(tw, name, body, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
