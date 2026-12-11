//go:build unix

package files

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
	"golang.org/x/sys/unix"
)

// countingCaller hands back a fresh socketpair and counts the spawns: it stands in for yubeos-priv.
type countingCaller struct{ spawns int }

func (c *countingCaller) CallFD(context.Context, string, priv.Meta, any, any) (*os.File, error) {
	c.spawns++
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	_ = os.NewFile(uintptr(fds[1]), "peer").Close()
	return os.NewFile(uintptr(fds[0]), "worker"), nil
}

// One session is handed out again for a minute and replaced after that, so a cached worker is never one the worker
// has already given up on (its own idle exit is five minutes).
func TestPrivWorkersReuseASessionForAMinute(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	caller := &countingCaller{}
	p := &PrivWorkers{Caller: caller, Now: func() time.Time { return now }}
	t.Cleanup(p.Close)

	first, err := p.Open(context.Background(), "alice")
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	now = now.Add(30 * time.Second)
	second, err := p.Open(context.Background(), "alice")
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	if second != first || caller.spawns != 1 {
		t.Fatalf("a session inside the window was not reused: spawns = %d", caller.spawns)
	}
	now = now.Add(SessionReuse + time.Second)
	third, err := p.Open(context.Background(), "alice")
	if err != nil {
		t.Fatalf("third open: %v", err)
	}
	if third == first || caller.spawns != 2 {
		t.Fatalf("an expired session was reused: spawns = %d", caller.spawns)
	}
	// A different account never shares the session of another one.
	if _, err := p.Open(context.Background(), "bob"); err != nil {
		t.Fatalf("bob: %v", err)
	}
	if caller.spawns != 3 {
		t.Fatalf("bob reused alice's worker: spawns = %d", caller.spawns)
	}
}
