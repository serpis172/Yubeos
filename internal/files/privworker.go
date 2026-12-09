package files

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/fsworker"
	"github.com/serpis172/Yubeos/internal/priv"
)

// FDCaller is the helper client this factory needs (priv.Client implements it).
type FDCaller interface {
	CallFD(ctx context.Context, method string, meta priv.Meta, params, result any) (*os.File, error)
}

// PrivWorkers opens per-account file workers through yubeos-priv and keeps them for a short while (ADR-0015 stage 3).
//
// The reuse window is deliberately shorter than the worker's own five-minute idle timeout: a cached session is
// therefore never one the worker has already given up on, and an account that stops browsing releases its process
// without the daemon having to track idle time exactly.
type PrivWorkers struct {
	Caller FDCaller
	// Reuse is how long a session is handed out again. Zero means the default (a minute).
	Reuse time.Duration
	Now   func() time.Time

	mu      sync.Mutex
	session map[string]*cachedWorker
}

type cachedWorker struct {
	sess *fsworker.Session
	at   time.Time
}

// SessionReuse is the default hand-out window of one worker.
const SessionReuse = time.Minute

func (p *PrivWorkers) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Open returns the worker for user, spawning one when there is no fresh session. The caller must not close it.
func (p *PrivWorkers) Open(ctx context.Context, user string) (Session, error) {
	if p.Caller == nil {
		return nil, fmt.Errorf("files: no helper client")
	}
	reuse := p.Reuse
	if reuse <= 0 {
		reuse = SessionReuse
	}
	now := p.now()
	p.mu.Lock()
	if c := p.session[user]; c != nil {
		if now.Sub(c.at) < reuse {
			c.at = now
			p.mu.Unlock()
			return c.sess, nil
		}
		delete(p.session, user)
		_ = c.sess.Close() // the worker exits on its next read
	}
	p.mu.Unlock()

	var result struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	fd, err := p.Caller.CallFD(ctx, "fsworker.spawn", priv.Meta{Actor: user},
		map[string]any{"user": user}, &result)
	if err != nil {
		return nil, fmt.Errorf("files: start the file worker for %s: %w", user, err)
	}
	if fd == nil {
		return nil, fmt.Errorf("files: the helper returned no worker socket")
	}
	sess, err := fsworker.NewSession(fd)
	_ = fd.Close() // NewSession duplicated it
	if err != nil {
		return nil, fmt.Errorf("files: file worker socket: %w", err)
	}
	p.mu.Lock()
	if p.session == nil {
		p.session = map[string]*cachedWorker{}
	}
	p.session[user] = &cachedWorker{sess: sess, at: now}
	p.mu.Unlock()
	return sess, nil
}

// Close ends every worker this factory started (daemon shutdown).
func (p *PrivWorkers) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, c := range p.session {
		_ = c.sess.Close()
		delete(p.session, name)
	}
}
