package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/backup"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
)

func postRestore(t *testing.T, h http.Handler, archive []byte, typed string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("archive", "state.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("typed", typed); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/v1/system/restore", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func restoreHandler(t *testing.T, stateDir string, latestSchema int) (http.Handler, *db.DB) {
	t.Helper()
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	h := New(Options{Config: config.Default(), Log: discard, Demo: true, UI: testUI(), DB: d,
		StateDir: stateDir, LatestSchema: latestSchema})
	return h, d
}

func archiveOf(t *testing.T, d *db.DB) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := backup.Export(context.Background(), d, "", "test-1", time.Now(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSystemRestoreQueuesAVerifiedArchive(t *testing.T) {
	state := t.TempDir()
	latest, err := db.LatestMigration(db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	h, d := restoreHandler(t, state, latest)

	w := postRestore(t, h, archiveOf(t, d), "restore")
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"queued":true`) || !strings.Contains(w.Body.String(), "restart") {
		t.Fatalf("body = %s", w.Body)
	}
	info, err := os.Stat(filepath.Join(state, backup.PendingName))
	if err != nil {
		t.Fatalf("the archive was not queued: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("queued archive mode = %v", info.Mode().Perm())
	}
}

func TestSystemRestoreRefusesWhatItCannotVerify(t *testing.T) {
	state := t.TempDir()
	latest, err := db.LatestMigration(db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	h, d := restoreHandler(t, state, latest)
	good := archiveOf(t, d)

	if w := postRestore(t, h, good, "please"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong typed status = %d", w.Code)
	}
	if w := postRestore(t, h, []byte("not an archive"), "restore"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("garbage status = %d: %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(state, backup.PendingName)); !os.IsNotExist(err) {
		t.Fatal("a refused upload must not be queued")
	}
	// An archive from the future is a conflict, not a validation error.
	if w := postRestore(t, h, good, "restore"); w.Code != http.StatusAccepted {
		t.Fatalf("good status = %d: %s", w.Code, w.Body)
	}
	h2, _ := restoreHandler(t, state, latest-1)
	if w := postRestore(t, h2, good, "restore"); w.Code != http.StatusConflict {
		t.Fatalf("newer archive status = %d: %s", w.Code, w.Body)
	}
	if w := postRestore(t, h, nil, "restore"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty status = %d", w.Code)
	}
}

func TestSystemRestoreNeedsAStateDirectory(t *testing.T) {
	h, d := restoreHandler(t, "", 0)
	if w := postRestore(t, h, archiveOf(t, d), "restore"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}
