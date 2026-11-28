package terminal

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// fakePty gives the manager two pipes: shell output flows outW → outR, keystrokes flow inW → inR.
type fakePty struct {
	outR       *io.PipeReader // session reads outR; the test writes outW
	outW       *io.PipeWriter
	inR        *io.PipeReader // session writes inW; the test reads inR
	inW        *io.PipeWriter
	mu         sync.Mutex
	cols, rows uint16
	terminated bool
	closeOnce  sync.Once
}

func newFakePty() *fakePty {
	or, ow := io.Pipe()
	ir, iw := io.Pipe()
	return &fakePty{outR: or, outW: ow, inR: ir, inW: iw}
}

func (f *fakePty) Read(p []byte) (int, error)  { return f.outR.Read(p) }
func (f *fakePty) Write(p []byte) (int, error) { return f.inW.Write(p) }
func (f *fakePty) Close() error {
	f.closeOnce.Do(func() {
		_ = f.outW.Close()
		_ = f.inW.Close()
	})
	return nil
}
func (f *fakePty) Resize(cols, rows uint16) error {
	f.mu.Lock()
	f.cols, f.rows = cols, rows
	f.mu.Unlock()
	return nil
}
func (f *fakePty) Terminate(time.Duration) {
	f.mu.Lock()
	f.terminated = true
	f.mu.Unlock()
	_ = f.Close()
}
func (f *fakePty) Pid() int { return 4242 }

type fakeSpawner struct {
	mu   sync.Mutex
	reqs []SpawnRequest
	pty  *fakePty
	err  error
}

func (f *fakeSpawner) Spawn(_ context.Context, req SpawnRequest) (Pty, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.pty, nil
}

func waitEvent(t *testing.T, a *Attachment, d time.Duration) Event {
	t.Helper()
	select {
	case ev, ok := <-a.Events():
		if !ok {
			t.Fatal("attachment closed")
		}
		return ev
	case <-time.After(d):
		t.Fatal("timed out waiting for a terminal event")
		return Event{}
	}
}

func TestCreateListAndAttach(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{MaxPerUser: 2, DetachedTTL: time.Minute, RingBytes: 1024})
	defer m.Close()

	info, err := m.Create(context.Background(), "alice", 100, 30)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if info.Cols != 100 || info.Rows != 30 || info.Pid != 4242 || info.Owner != "" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if got := sp.reqs[0]; got.User != "alice" || got.Cols != 100 || got.Rows != 30 {
		t.Fatalf("spawn request = %+v", got)
	}
	if list := m.List("alice", false); len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("list = %+v", list)
	}
	if list := m.List("bob", false); len(list) != 0 {
		t.Fatalf("bob must not see alice's session: %+v", list)
	}
	if _, err := m.Attach(info.ID, "bob"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("attach as bob: %v", err)
	}

	a, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := sp.pty.outW.Write([]byte("hello")); err != nil {
		t.Fatalf("write output: %v", err)
	}
	ev := waitEvent(t, a, 2*time.Second)
	if string(ev.Data) != "hello" {
		t.Fatalf("event data = %q", ev.Data)
	}
	if !a.Write([]byte("ls\n")) {
		t.Fatal("write was dropped")
	}
	buf := make([]byte, 3)
	if _, err := io.ReadFull(sp.pty.inR, buf); err != nil {
		t.Fatalf("read keystrokes: %v", err)
	}
	if string(buf) != "ls\n" {
		t.Fatalf("keystrokes = %q", buf)
	}
	if err := a.Resize(132, 43); err != nil {
		t.Fatalf("resize: %v", err)
	}
	sp.pty.mu.Lock()
	cols, rows := sp.pty.cols, sp.pty.rows
	sp.pty.mu.Unlock()
	if cols != 132 || rows != 43 {
		t.Fatalf("resize = %dx%d", cols, rows)
	}
	a.Close()
	if list := m.List("alice", false); len(list) != 1 || list[0].Attached {
		t.Fatalf("detached list = %+v", list)
	}
}

func TestReattachReplaysBufferedOutput(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: time.Minute, RingBytes: 8})
	defer m.Close()
	info, err := m.Create(context.Background(), "alice", 80, 24)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := sp.pty.outW.Write([]byte("0123456789")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = waitEvent(t, a, 2*time.Second)
	a.Close()

	b, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("re-attach: %v", err)
	}
	defer b.Close()
	if got := string(b.Replay()); got != "23456789" {
		t.Fatalf("replay = %q, want the last 8 bytes", got)
	}
}

func TestPerUserLimitAndKill(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{MaxPerUser: 1, DetachedTTL: time.Minute})
	defer m.Close()
	info, err := m.Create(context.Background(), "alice", 80, 24)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := m.Create(context.Background(), "alice", 80, 24); !errors.Is(err, ErrTooMany) {
		t.Fatalf("second create = %v, want ErrTooMany", err)
	}
	if _, err := m.Create(context.Background(), "bob", 80, 24); err != nil {
		t.Fatalf("bob create: %v", err)
	}
	if err := m.Kill(info.ID, "bob", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("kill as bob = %v", err)
	}
	if err := m.Kill(info.ID, "alice", false); err != nil {
		t.Fatalf("kill: %v", err)
	}
	sp.pty.mu.Lock()
	terminated := sp.pty.terminated
	sp.pty.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for !terminated && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		sp.pty.mu.Lock()
		terminated = sp.pty.terminated
		sp.pty.mu.Unlock()
	}
	if !terminated {
		t.Fatal("kill did not terminate the PTY")
	}
}

func TestSweepReapsDetachedSessions(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: 20 * time.Millisecond})
	defer m.Close()
	info, err := m.Create(context.Background(), "alice", 80, 24)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	m.sweep()
	if list := m.List("alice", true); len(list) != 0 {
		t.Fatalf("session not reaped: %+v", list)
	}
	if err := m.Kill(info.ID, "alice", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kill after reap = %v", err)
	}
}

func TestOutputIsDroppedForSlowClientButBuffered(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: time.Minute, RingBytes: 1 << 20})
	defer m.Close()
	info, err := m.Create(context.Background(), "alice", 80, 24)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer a.Close()
	// Do not read Events: the queue fills, then output is dropped for this client only.
	chunk := make([]byte, maxChunk)
	for i := 0; i < outQueue+5; i++ {
		if _, err := sp.pty.outW.Write(chunk); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		dropped := a.dropped
		a.mu.Unlock()
		if dropped > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Lock()
	dropped := a.dropped
	a.mu.Unlock()
	if dropped == 0 {
		t.Fatal("expected dropped bytes for the slow client")
	}
	if got := len(m.List("alice", false)); got != 1 {
		t.Fatalf("session disappeared: %d", got)
	}
}

func TestExitNotifiesAttachment(t *testing.T) {
	sp := &fakeSpawner{pty: newFakePty()}
	m := New(sp, nil, Config{DetachedTTL: time.Minute})
	defer m.Close()
	info, err := m.Create(context.Background(), "alice", 80, 24)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, err := m.Attach(info.ID, "alice")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer a.Close()
	_ = sp.pty.outW.Close() // the shell exits
	ev := waitEvent(t, a, 2*time.Second)
	if !ev.Exit {
		t.Fatalf("expected an exit event, got %+v", ev)
	}
	if list := m.List("alice", false); len(list) != 1 || !list[0].Exited {
		t.Fatalf("exited session not reported: %+v", list)
	}
}

func TestCreateSurfacesSpawnError(t *testing.T) {
	sp := &fakeSpawner{err: errors.New("helper down")}
	m := New(sp, nil, Config{})
	defer m.Close()
	if _, err := m.Create(context.Background(), "alice", 80, 24); err == nil || !errors.Is(err, sp.err) {
		t.Fatalf("create error = %v", err)
	}
}
