package repopapers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestArxivErrorDoesNotPanicOnZeroValueClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	h := &HTTP{ArxivURL: srv.URL}
	if _, err := h.Papers(context.Background(), nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestArxivErrorIsRecordedInStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	h := &HTTP{ArxivURL: srv.URL}
	_, _ = h.Papers(context.Background(), nil)
	for _, st := range h.Status() {
		if st.Name == "arxiv" && st.LastError == "" {
			t.Fatal("arxiv failure not reported in Status")
		}
	}
}

func TestThrottleSpacesRequests(t *testing.T) {
	h := &HTTP{}
	gap := 60 * time.Millisecond
	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := h.throttle(context.Background(), gap); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 2*gap {
		t.Fatalf("3 calls took %v, want >= %v", el, 2*gap)
	}
}

func TestThrottleHonoursContext(t *testing.T) {
	h := &HTTP{}
	_ = h.throttle(context.Background(), time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := h.throttle(ctx, time.Hour); err == nil {
		t.Fatal("expected context error")
	}
}
