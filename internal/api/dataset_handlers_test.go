package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/storage"
)

// datasetHandler wires the mock storage backend and a real policy store, so a test can save a policy over HTTP and then
// watch the apply job take the snapshot it asked for.
func datasetHandler(t *testing.T) (http.Handler, *storage.Mock, *jobs.Service) {
	t.Helper()
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	jobSvc := &jobs.Service{DB: d.DB, Log: discard}
	mock := storage.NewMock()
	svc := &storage.Service{B: mock, Meta: &storage.MetaMem{}, Plans: storage.NewPlans(),
		Policies: storage.PolicyDB{SQL: d.DB}}
	h := New(Options{Config: config.Default(), Log: discard, Demo: true, UI: testUI(), DB: d, Jobs: jobSvc, Storage: svc})
	return h, mock, jobSvc
}

func jsonCall(h http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			panic(err)
		}
		rdr = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, target, rdr)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func waitJob(t *testing.T, h http.Handler, id string) jobs.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("job %s never finished", id)
		}
		w := do(h, "GET", "/api/v1/jobs/"+id, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("get job = %d: %s", w.Code, w.Body)
		}
		var job jobs.Job
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.State.Terminal() {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestPolicyApplyTakesTheSnapshot is the end-to-end path the job existed for: a saved policy, POST /policies/apply and
// the snapshot the runner would have taken. The previous handler test only applied an empty policy list and never
// reached ApplyPolicy/CreateSnapshot.
func TestPolicyApplyTakesTheSnapshot(t *testing.T) {
	h, _, _ := datasetHandler(t)

	w := jsonCall(h, "PUT", "/api/v1/storage/policies", map[string]any{
		"dataset": "tank/media", "hourly": 0, "daily": 1, "weekly": 0,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save policy = %d: %s", w.Code, w.Body)
	}

	w = jsonCall(h, "POST", "/api/v1/storage/policies/apply", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply = %d: %s", w.Code, w.Body)
	}
	var started struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || started.JobID == "" {
		t.Fatalf("apply body = %s (%v)", w.Body, err)
	}
	job := waitJob(t, h, started.JobID)
	if job.State != jobs.Succeeded {
		t.Fatalf("state = %s (%s)", job.State, job.Error)
	}
	if job.Message != "1 snapshots created, 0 pruned" {
		t.Fatalf("message = %q", job.Message)
	}

	var snaps struct {
		Items []storage.Snapshot `json:"items"`
	}
	w = do(h, "GET", "/api/v1/storage/snapshots?dataset=tank%2Fmedia", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("snapshots = %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snaps); err != nil {
		t.Fatal(err)
	}
	if len(snaps.Items) != 1 {
		t.Fatalf("snapshots = %+v", snaps.Items)
	}
	if got := snaps.Items[0]; got.Dataset != "tank/media" || !strings.HasPrefix(got.Short, "yubeos-auto-daily-") {
		t.Fatalf("snapshot = %+v", got)
	}

	// The same daily bucket already has its snapshot: a second run must not take another one.
	w = jsonCall(h, "POST", "/api/v1/storage/policies/apply", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("second apply = %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if job = waitJob(t, h, started.JobID); job.State != jobs.Succeeded {
		t.Fatalf("second state = %s (%s)", job.State, job.Error)
	}
	if job.Message != "0 snapshots created, 0 pruned" {
		t.Fatalf("second message = %q", job.Message)
	}
	w = do(h, "GET", "/api/v1/storage/snapshots?dataset=tank%2Fmedia", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &snaps); err != nil {
		t.Fatal(err)
	}
	if len(snaps.Items) != 1 {
		t.Fatalf("a second snapshot was taken: %+v", snaps.Items)
	}
}

// TestSnapshotFileDiffAndRestore covers the browse + single-file path over the mock backend.
func TestSnapshotFileDiffAndRestore(t *testing.T) {
	h, mock, _ := datasetHandler(t)
	if err := mock.WriteFile("tank/media", "films/a.mkv", []byte("old")); err != nil {
		t.Fatal(err)
	}
	w := jsonCall(h, "POST", "/api/v1/storage/snapshots", map[string]any{"dataset": "tank/media", "name": "before-edit"})
	if w.Code != http.StatusCreated {
		t.Fatalf("snapshot = %d: %s", w.Code, w.Body)
	}
	if err := mock.WriteFile("tank/media", "films/a.mkv", []byte("new content")); err != nil {
		t.Fatal(err)
	}

	w = do(h, "GET", "/api/v1/storage/snapshots/diff?dataset=tank%2Fmedia&snapshot=before-edit", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("diff = %d: %s", w.Code, w.Body)
	}
	var diff struct {
		Items []storage.SnapshotChange `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if len(diff.Items) != 1 || diff.Items[0].Kind != storage.SnapshotModified || diff.Items[0].Path != "films/a.mkv" {
		t.Fatalf("diff = %+v", diff.Items)
	}

	if w = jsonCall(h, "POST", "/api/v1/storage/snapshots/restore-file", map[string]any{
		"dataset": "tank/media", "snapshot": "before-edit", "path": "films/a.mkv", "typed": "wrong",
	}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong typed = %d: %s", w.Code, w.Body)
	}
	if content, _ := mock.FileContent("tank/media", "films/a.mkv"); string(content) != "new content" {
		t.Fatalf("a refused restore changed the file: %q", content)
	}
	if w = jsonCall(h, "POST", "/api/v1/storage/snapshots/restore-file", map[string]any{
		"dataset": "tank/media", "snapshot": "before-edit", "path": "../etc/passwd", "typed": "tank/media@before-edit",
	}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("hostile path = %d: %s", w.Code, w.Body)
	}

	w = jsonCall(h, "POST", "/api/v1/storage/snapshots/restore-file", map[string]any{
		"dataset": "tank/media", "snapshot": "before-edit", "path": "films/a.mkv", "typed": "tank/media@before-edit",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("restore = %d: %s", w.Code, w.Body)
	}
	var restored storage.SnapshotFileRestore
	if err := json.Unmarshal(w.Body.Bytes(), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Path != "films/a.mkv" || restored.SizeBytes != 3 {
		t.Fatalf("restore = %+v", restored)
	}
	if content, _ := mock.FileContent("tank/media", "films/a.mkv"); string(content) != "old" {
		t.Fatalf("content after restore = %q", content)
	}
	w = do(h, "GET", "/api/v1/storage/snapshots/diff?dataset=tank%2Fmedia&snapshot=before-edit", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if len(diff.Items) != 0 {
		t.Fatalf("diff after restore = %+v", diff.Items)
	}

	if w = jsonCall(h, "POST", "/api/v1/storage/snapshots/restore-file", map[string]any{
		"dataset": "tank/media", "snapshot": "before-edit", "path": "films/missing.mkv", "typed": "tank/media@before-edit",
	}); w.Code != http.StatusNotFound {
		t.Fatalf("missing file = %d: %s", w.Code, w.Body)
	}
}
