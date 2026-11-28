//go:build linux

package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/terminal"
)

// TestTerminalWebSocketRealShell runs the demo wiring end to end: LocalSpawner starts /bin/sh on a real PTY and
// the bytes travel through the WebSocket bridge.
func TestTerminalWebSocketRealShell(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := terminal.New(terminal.LocalSpawner{Shell: "/bin/sh"}, log, terminal.Config{DetachedTTL: time.Minute})
	t.Cleanup(mgr.Close)
	h := New(Options{Config: config.Default(), Log: log, Demo: true, Terminal: mgr})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	resp, err := http.Post(srv.URL+"/api/v1/terminal/sessions", "application/json", strings.NewReader(`{"cols":100,"rows":30}`))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create status = %d: %s", resp.StatusCode, b)
	}
	var info terminal.Info
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/terminal/"+info.ID, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	if err := conn.Write(ctx, websocket.MessageBinary, []byte("echo terminal-real-shell-ok; exit\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	var out strings.Builder
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read (output so far %q): %v", out.String(), err)
		}
		if typ == websocket.MessageBinary {
			out.Write(data)
		}
		if strings.Contains(out.String(), "terminal-real-shell-ok") {
			break
		}
	}

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/terminal/sessions/"+info.ID, nil)
	del, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	del.Body.Close()
}
