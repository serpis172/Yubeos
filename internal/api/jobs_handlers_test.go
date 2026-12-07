package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/storage"
)

func jobsHandler(t *testing.T) (http.Handler, *jobs.Service) {
	t.Helper()
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	jobSvc := &jobs.Service{DB: d.DB, Log: discard}
	svc := &storage.Service{B: storage.NewMock(), Meta: &storage.MetaMem{}, Plans: storage.NewPlans()}
	h := New(Options{Config: config.Default(), Log: discard, Demo: true, UI: testUI(), DB: d, Jobs: jobSvc, Storage: svc})
	return h, jobSvc
}

func TestJobsRoutesFollowARun(t *testing.T) {
	h, _ := jobsHandler(t)

	w := do(h, "POST", "/api/v1/storage/policies/apply", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply = %d: %s", w.Code, w.Body)
	}
	var started struct {
		JobID string `json:"jobId"`
		Kind  string `json:"kind"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || started.JobID == "" || started.Kind != "storage.snapshot.policy" {
		t.Fatalf("apply body = %s (%v)", w.Body, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("the job never finished")
		}
		w := do(h, "GET", "/api/v1/jobs/"+started.JobID, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("get = %d: %s", w.Code, w.Body)
		}
		var job jobs.Job
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.State.Terminal() {
			if job.State != jobs.Succeeded {
				t.Fatalf("state = %s (%s)", job.State, job.Error)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	w = do(h, "GET", "/api/v1/jobs?limit=5", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), started.JobID) {
		t.Fatalf("list = %d: %s", w.Code, w.Body)
	}
	if got := do(h, "GET", "/api/v1/jobs?limit=0", nil); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad limit = %d", got.Code)
	}
	if got := do(h, "GET", "/api/v1/jobs?state=bogus", nil); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad state = %d", got.Code)
	}
	if got := do(h, "GET", "/api/v1/jobs/missing", nil); got.Code != http.StatusNotFound {
		t.Fatalf("missing = %d", got.Code)
	}
	// A finished job cannot be cancelled: 409, and the row is unchanged.
	if got := do(h, "POST", "/api/v1/jobs/"+started.JobID+"/cancel", nil); got.Code != http.StatusConflict {
		t.Fatalf("cancel finished = %d: %s", got.Code, got.Body)
	}
}

func TestJobsNeedsARegistry(t *testing.T) {
	h := newHandler(true, nil)
	if w := do(h, "GET", "/api/v1/jobs", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}
