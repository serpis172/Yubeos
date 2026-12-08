package terminal

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readCast parses an asciicast v2 file: the header and the [seconds, kind, data] events written so far.
func readCast(t *testing.T, path string) (asciicastHeader, [][]any) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open cast: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var hdr asciicastHeader
	if !sc.Scan() {
		t.Fatal("empty cast file")
	}
	if err := json.Unmarshal(sc.Bytes(), &hdr); err != nil {
		t.Fatalf("header: %v (%q)", err, sc.Text())
	}
	var events [][]any
	for sc.Scan() {
		var ev []any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("event %q: %v", sc.Text(), err)
		}
		events = append(events, ev)
	}
	return hdr, events
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRecordSessionsWritesAnAsciicast(t *testing.T) {
	dir := t.TempDir()
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: time.Minute, RingBytes: 1024, Record: true, RecordDir: dir})
	defer m.Close()

	info, err := m.Create(context.Background(), "alice", 100, 30)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.cast"))
	if len(matches) != 1 || !strings.Contains(filepath.Base(matches[0]), info.ID) {
		t.Fatalf("recordings = %v, want one file named after the session", matches)
	}
	path := matches[0]
	if st, err := os.Stat(path); err != nil {
		t.Fatalf("stat: %v", err)
	} else if st.Mode().Perm() != 0o600 {
		t.Fatalf("recording mode = %v, want 0600", st.Mode().Perm())
	}

	if _, err := sp.pty.outW.Write([]byte("hello world")); err != nil {
		t.Fatalf("write output: %v", err)
	}
	// Count lines rather than parsing: the file is being appended to until the session ends.
	castLines := func() int {
		b, err := os.ReadFile(path)
		if err != nil {
			return 0
		}
		return strings.Count(string(b), "\n")
	}
	waitFor(t, "the output event", func() bool { return castLines() >= 2 })
	// Keystrokes go through the input pump, which records them before writing to the PTY.
	a, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if !a.Write([]byte("ls\n")) {
		t.Fatal("input was dropped")
	}
	a.Close()
	waitFor(t, "the input event", func() bool { return castLines() >= 3 })

	m.Close() // terminates the session and closes the recorder
	hdr, evs := readCast(t, path)
	if hdr.Version != 2 || hdr.Width != 100 || hdr.Height != 30 || hdr.Timestamp == 0 {
		t.Fatalf("header = %+v", hdr)
	}
	if len(evs) != 2 {
		t.Fatalf("events = %v", evs)
	}
	if evs[0][1] != "o" || evs[0][2] != "hello world" {
		t.Fatalf("output event = %v", evs[0])
	}
	if evs[1][1] != "i" || evs[1][2] != "ls\n" {
		t.Fatalf("input event = %v", evs[1])
	}
	for _, ev := range evs {
		if _, ok := ev[0].(float64); !ok || !(ev[0].(float64) >= 0) {
			t.Fatalf("event timestamp = %v", ev[0])
		}
	}
}

func TestRecordingIsOffByDefault(t *testing.T) {
	dir := t.TempDir()
	m := New(&fakeSpawner{pty: newFakePty()}, nil, Config{DetachedTTL: time.Minute, RecordDir: dir})
	defer m.Close()
	if _, err := m.Create(context.Background(), "alice", 80, 24); err != nil {
		t.Fatalf("create: %v", err)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("recordings written while disabled: %v", entries)
	}
}

func TestRecordingFailureKeepsTheSession(t *testing.T) {
	dir := t.TempDir()
	// A regular file where the directory should be makes MkdirAll fail: the session must still start.
	blocked := filepath.Join(dir, "recordings")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: time.Minute, Record: true, RecordDir: blocked})
	defer m.Close()
	if _, err := m.Create(context.Background(), "alice", 80, 24); err != nil {
		t.Fatalf("create must succeed without a usable recording directory: %v", err)
	}
	if _, err := sp.pty.outW.Write([]byte("ok")); err != nil {
		t.Fatalf("output: %v", err)
	}
	if list := m.List("alice", false); len(list) != 1 {
		t.Fatalf("session disappeared: %+v", list)
	}
}
