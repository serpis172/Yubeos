//go:build linux

package terminal

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// TestLocalSpawnerRunsRealShell covers the --demo path end to end: create → attach → keystrokes → output.
func TestLocalSpawnerRunsRealShell(t *testing.T) {
	m := New(LocalSpawner{Shell: "/bin/sh"}, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{DetachedTTL: time.Minute})
	defer m.Close()
	info, err := m.Create(context.Background(), "demo", 100, 30)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, err := m.Attach(info.ID, "demo")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer a.Close()
	if !a.Write([]byte("echo demo-shell-ok\n")) {
		t.Fatal("keystrokes were dropped")
	}
	var out strings.Builder
	deadline := time.After(10 * time.Second)
	for !strings.Contains(out.String(), "demo-shell-ok") {
		select {
		case ev := <-a.Events():
			out.Write(ev.Data)
			if ev.Exit {
				t.Fatalf("shell exited before echoing: %q", out.String())
			}
		case <-deadline:
			t.Fatalf("timed out; output so far: %q", out.String())
		}
	}
}
