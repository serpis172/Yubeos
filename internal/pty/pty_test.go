//go:build linux

package pty

import (
	"bytes"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testEnv() []string {
	return []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + os.TempDir(), "TERM=xterm-256color"}
}

// readUntil collects output until want appears or the deadline expires.
func readUntil(t *testing.T, s *Session, want string, d time.Duration) string {
	t.Helper()
	var buf bytes.Buffer
	deadline := time.Now().Add(d)
	chunk := make(chan []byte)
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := s.Master.Read(b)
			if n > 0 {
				chunk <- append([]byte(nil), b[:n]...)
			}
			if err != nil {
				close(chunk)
				return
			}
		}
	}()
	for time.Now().Before(deadline) && !strings.Contains(buf.String(), want) {
		select {
		case p, ok := <-chunk:
			if !ok {
				return buf.String()
			}
			buf.Write(p)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return buf.String()
}

func TestSpawnEchoThroughPTY(t *testing.T) {
	s, err := Spawn(Request{Shell: "/bin/sh", Args: []string{"-c", `read x; printf 'got:%s\n' "$x"`}, Env: testEnv(), Cols: 80, Rows: 24, UID: -1, GID: -1, ChownSlave: -1})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer s.Close()
	if _, err := s.Master.Write([]byte("world\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := readUntil(t, s, "got:world", 5*time.Second)
	if !strings.Contains(got, "got:world") {
		t.Fatalf("output = %q, want got:world", got)
	}
	if err := s.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code := s.ExitCode(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

func TestSpawnHonoursInitialWindowSize(t *testing.T) {
	s, err := Spawn(Request{Shell: "/bin/sh", Args: []string{"-c", "stty size"}, Env: testEnv(), Cols: 100, Rows: 30, UID: -1, GID: -1, ChownSlave: -1})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer s.Close()
	got := readUntil(t, s, "30 100", 5*time.Second)
	if !strings.Contains(got, "30 100") {
		t.Fatalf("stty size output = %q, want 30 100", got)
	}
}

func TestResizeReachesChild(t *testing.T) {
	s, err := Spawn(Request{Shell: "/bin/sh", Args: []string{"-c", "sleep 0.3; stty size"}, Env: testEnv(), Cols: 80, Rows: 24, UID: -1, GID: -1, ChownSlave: -1})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer s.Close()
	if err := s.Resize(132, 43); err != nil {
		t.Fatalf("resize: %v", err)
	}
	got := readUntil(t, s, "43 132", 5*time.Second)
	if !strings.Contains(got, "43 132") {
		t.Fatalf("stty size output = %q, want 43 132", got)
	}
}

func TestTerminateKillsProcessGroup(t *testing.T) {
	s, err := Spawn(Request{Shell: "/bin/sh", Args: []string{"-c", "sleep 30"}, Env: testEnv(), Cols: 80, Rows: 24, UID: -1, GID: -1, ChownSlave: -1})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer s.Close()
	if err := s.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after SIGTERM")
	}
}

func TestRejectsRelativeShell(t *testing.T) {
	if _, err := Spawn(Request{Shell: "sh"}); err == nil {
		t.Fatal("expected an error for a relative shell path")
	}
}
