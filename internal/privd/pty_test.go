//go:build unix

package privd

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// TestSpawnOverSocket exercises the whole helper path: registry + SCM_RIGHTS + a real login shell.
// It runs as the unprivileged developer (uid 0 would be refused by design).
func TestSpawnOverSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: pty.spawn refuses uid 0; covered by the VM lab")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "priv.sock")
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	srv := NewServer(log, uint32(os.Geteuid()))
	ptySvc := NewPTY(log)
	ptySvc.Register(srv)
	defer ptySvc.CloseAll()
	ln, err := ListenUnix(sock, "")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	client := priv.NewClient(sock)
	var out struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
	defer ccancel()
	file, err := client.CallFD(cctx, "pty.spawn", priv.Meta{Actor: me.Username}, map[string]any{
		"user": me.Username, "cols": 80, "rows": 24, "shell": "/bin/sh",
	}, &out)
	if err != nil {
		t.Fatalf("pty.spawn: %v", err)
	}
	if file == nil || out.ID == "" || out.Pid <= 0 {
		t.Fatalf("unexpected spawn result: id=%q pid=%d file=%v", out.ID, out.Pid, file)
	}
	defer file.Close()

	if _, err := file.Write([]byte("echo yubeos-terminal-ok; exit\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	var buf bytes.Buffer
	deadline := time.Now().Add(10 * time.Second)
	chunk := make([]byte, 4096)
	for time.Now().Before(deadline) && !strings.Contains(buf.String(), "yubeos-terminal-ok") {
		_ = file.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, err := file.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
		}
		if err != nil && !strings.Contains(err.Error(), "timeout") {
			break
		}
	}
	if !strings.Contains(buf.String(), "yubeos-terminal-ok") {
		t.Fatalf("shell output = %q", buf.String())
	}

	// resize and kill are idempotent for the daemon and must not error on a live session
	actx, acancel := context.WithTimeout(ctx, 5*time.Second)
	defer acancel()
	if err := client.Call(actx, "pty.resize", priv.Meta{}, map[string]any{"id": out.ID, "cols": 100, "rows": 30}, nil); err != nil && !isNotFound(err) {
		t.Fatalf("pty.resize: %v", err)
	}
	if err := client.Call(actx, "pty.kill", priv.Meta{}, map[string]any{"id": out.ID}, nil); err != nil {
		t.Fatalf("pty.kill: %v", err)
	}
	if err := client.Call(actx, "pty.kill", priv.Meta{}, map[string]any{"id": out.ID}, nil); err != nil {
		t.Fatalf("pty.kill must be idempotent: %v", err)
	}
}

func isNotFound(err error) bool {
	var pe *priv.Error
	return err != nil && (asPrivError(err, &pe) && pe.Code == priv.CodeNotFound)
}

func asPrivError(err error, target **priv.Error) bool {
	pe, ok := err.(*priv.Error)
	if ok {
		*target = pe
	}
	return ok
}

func TestSpawnRefusesRoot(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	p := NewPTY(log)
	_, err := p.spawn(context.Background(), priv.Meta{}, []byte(`{"user":"root","cols":80,"rows":24}`))
	pe, ok := err.(*priv.Error)
	if !ok || pe.Code != priv.CodeForbidden {
		t.Fatalf("spawn root error = %v, want forbidden", err)
	}
}
