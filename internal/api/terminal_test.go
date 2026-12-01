package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/terminal"
)

// apiFakePty is a terminal.Pty with a scripted output pipe and a captured input pipe.
type apiFakePty struct {
	outR       *io.PipeReader
	outWriter  *io.PipeWriter
	inR        *io.PipeReader
	inWriter   *io.PipeWriter
	mu         sync.Mutex
	terminated bool
}

func newAPIFakePty() *apiFakePty {
	or, ow := io.Pipe()
	ir, iw := io.Pipe()
	return &apiFakePty{outR: or, outWriter: ow, inR: ir, inWriter: iw}
}

func (f *apiFakePty) Read(p []byte) (int, error)  { return f.outR.Read(p) }
func (f *apiFakePty) Write(p []byte) (int, error) { return f.inWriter.Write(p) }
func (f *apiFakePty) Close() error {
	_ = f.outWriter.Close()
	_ = f.inWriter.Close()
	return nil
}
func (f *apiFakePty) Resize(uint16, uint16) error { return nil }
func (f *apiFakePty) Terminate(time.Duration) {
	f.mu.Lock()
	f.terminated = true
	f.mu.Unlock()
	_ = f.Close()
}
func (f *apiFakePty) Pid() int { return 99 }

type apiSpawner struct {
	mu  sync.Mutex
	pty *apiFakePty
	err error
}

func (s *apiSpawner) Spawn(context.Context, terminal.SpawnRequest) (terminal.Pty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return s.pty, nil
}

func newTerminalTestServer(t *testing.T) (*httptest.Server, *terminal.Manager, *apiFakePty) {
	t.Helper()
	sp := &apiSpawner{pty: newAPIFakePty()}
	mgr := terminal.New(sp, slog.New(slog.NewTextHandler(io.Discard, nil)), terminal.Config{DetachedTTL: time.Minute})
	t.Cleanup(mgr.Close)
	cfg := config.Default()
	h := New(Options{Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Demo: true, Terminal: mgr})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, mgr, sp.pty
}

func TestTerminalRESTLifecycle(t *testing.T) {
	srv, _, pty := newTerminalTestServer(t)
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
	if info.ID == "" || info.Cols != 100 || info.Rows != 30 || info.Exited {
		t.Fatalf("info = %+v", info)
	}

	list, err := http.Get(srv.URL + "/api/v1/terminal/sessions")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	defer list.Body.Close()
	var body struct {
		Items []terminal.Info `json:"items"`
	}
	if err := json.NewDecoder(list.Body).Decode(&body); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.StatusCode != http.StatusOK || len(body.Items) != 1 || body.Items[0].ID != info.ID {
		t.Fatalf("list status=%d body=%+v", list.StatusCode, body)
	}

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/terminal/sessions/"+info.ID, nil)
	del, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	del.Body.Close()
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", del.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pty.mu.Lock()
		done := pty.terminated
		pty.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pty.mu.Lock()
	terminated := pty.terminated
	pty.mu.Unlock()
	if !terminated {
		t.Fatal("delete did not terminate the PTY")
	}
}

func TestTerminalWebSocketBridge(t *testing.T) {
	srv, _, pty := newTerminalTestServer(t)
	resp, err := http.Post(srv.URL+"/api/v1/terminal/sessions", "application/json", strings.NewReader(`{"cols":80,"rows":24}`))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var info terminal.Info
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatalf("decode: %v", err)
	}
	resp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/terminal/" + info.ID
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read replay: %v", err)
	}
	if typ != websocket.MessageText || !bytes.Contains(data, []byte(`"t":"replay"`)) {
		t.Fatalf("first frame = %d %s", typ, data)
	}

	if err := conn.Write(ctx, websocket.MessageBinary, []byte("echo hi\n")); err != nil {
		t.Fatalf("write keystrokes: %v", err)
	}
	got := make([]byte, 8)
	if _, err := io.ReadFull(pty.inR, got); err != nil {
		t.Fatalf("helper did not receive keystrokes: %v", err)
	}
	if string(got) != "echo hi\n" {
		t.Fatalf("keystrokes = %q", got)
	}

	if _, err := pty.outWriter.Write([]byte("shell says hi\r\n")); err != nil {
		t.Fatalf("write output: %v", err)
	}
	typ, data, err = conn.Read(ctx)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if typ != websocket.MessageBinary || string(data) != "shell says hi\r\n" {
		t.Fatalf("output frame = %d %q", typ, data)
	}
}

func TestTerminalWebSocketUnknownSession(t *testing.T) {
	srv, _, _ := newTerminalTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/terminal/does-not-exist", nil)
	if err == nil {
		t.Fatal("expected the upgrade to fail")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %v, want 404", resp)
	}
}
