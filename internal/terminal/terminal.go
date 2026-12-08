// Package terminal owns browser terminal sessions: one PTY per session, a replay ring buffer, re-attachment
// after a reload and the idle/detached life cycle (docs/modules/terminal.md).
//
// The shell itself is never started here: a Spawner does that (the privileged helper in production, an
// in-process spawner in --demo). This package only moves bytes and enforces limits.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Errors returned to the API layer.
var (
	ErrNotFound  = errors.New("terminal: session not found")
	ErrForbidden = errors.New("terminal: session belongs to another user")
	ErrTooMany   = errors.New("terminal: too many sessions")
)

const (
	// DefaultRing is the per-session replay buffer (docs/modules/terminal.md §1: 1 MiB).
	DefaultRing = 1 << 20
	// maxChunk bounds one read from the PTY and therefore one WebSocket binary frame.
	maxChunk = 16 << 10
	// outQueue bounds the events buffered for one browser tab before output is dropped for that client only.
	outQueue = 32
	// inputQueue bounds pending keystrokes; a client that floods input cannot block the output pump.
	inputQueue = 64
)

// Pty is one live terminal: the master side of a PTY.
type Pty interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Terminate(grace time.Duration)
	Pid() int
}

// exitCoder is optional: a Pty that can report its exit status.
type exitCoder interface{ ExitCode() int }

// SpawnRequest is what a Spawner needs to start a shell for one account.
type SpawnRequest struct {
	User       string // Linux account name
	Shell      string // optional absolute override (terminal.shell)
	Cols, Rows uint16
}

// Spawner starts a shell on a fresh PTY.
type Spawner interface {
	Spawn(ctx context.Context, req SpawnRequest) (Pty, error)
}

// Config tunes the manager; zero values take the documented defaults.
type Config struct {
	MaxPerUser  int
	MaxTotal    int
	DetachedTTL time.Duration // how long a session survives with no attached browser
	IdleTimeout time.Duration // 0 disables
	RingBytes   int
	Cols, Rows  uint16
	// Record turns on session recording (terminal.recordSessions): every session writes an asciicast v2 file into
	// RecordDir (created 0700). A session whose file cannot be created still starts: recording must never cost the
	// user their shell.
	Record    bool
	RecordDir string
}

func (c Config) withDefaults() Config {
	if c.MaxPerUser <= 0 {
		c.MaxPerUser = 5
	}
	if c.MaxTotal <= 0 {
		c.MaxTotal = 64
	}
	if c.DetachedTTL <= 0 {
		c.DetachedTTL = 30 * time.Minute
	}
	if c.RingBytes <= 0 {
		c.RingBytes = DefaultRing
	}
	if c.Cols == 0 {
		c.Cols = 120
	}
	if c.Rows == 0 {
		c.Rows = 32
	}
	return c
}

// Info is the API representation of a session (never contains buffered output).
type Info struct {
	ID           string    `json:"id"`
	Owner        string    `json:"owner,omitempty"` // only filled for administrators listing every session
	CreatedAt    time.Time `json:"createdAt"`
	LastActivity time.Time `json:"lastActivity"`
	Cols         uint16    `json:"cols"`
	Rows         uint16    `json:"rows"`
	Pid          int       `json:"pid"`
	Attached     bool      `json:"attached"`
	Exited       bool      `json:"exited"`
}

// Event is one thing the browser must render (output, a dropped-output notice, the end of the shell).
type Event struct {
	Data     []byte
	Dropped  int
	Exit     bool
	ExitCode int
}

// Attachment is one browser tab connected to a session. Its Channels are read by the WebSocket writer.
type Attachment struct {
	session *Session
	replay  []byte
	out     chan Event
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	dropped int
}

// Replay is the buffered output captured when the tab attached; the caller must reset its terminal before
// writing it, otherwise reconnects would duplicate text.
func (a *Attachment) Replay() []byte { return a.replay }

// Events is closed when the attachment ends.
func (a *Attachment) Events() <-chan Event { return a.out }

// Closed is closed when the attachment is detached (session killed, replaced by a newer tab, or manager shutdown).
func (a *Attachment) Closed() <-chan struct{} { return a.closed }

// Write sends keystrokes to the shell. It returns false when the input queue is full (nothing is blocked).
func (a *Attachment) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	select {
	case <-a.closed:
		return false
	default:
	}
	select {
	case a.session.in <- cp:
		a.session.touch()
		return true
	default:
		return false
	}
}

// Resize forwards a window-size change to the PTY (the kernel signals SIGWINCH to the shell).
func (a *Attachment) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 || cols > 1000 || rows > 1000 {
		return errors.New("terminal: cols and rows must be 1..1000")
	}
	if err := a.session.pty.Resize(cols, rows); err != nil {
		return err
	}
	a.session.mu.Lock()
	a.session.cols, a.session.rows = cols, rows
	a.session.mu.Unlock()
	return nil
}

// Pid exposes the shell pid (tests, audit).
func (a *Attachment) Pid() int { return a.session.pty.Pid() }

// Close detaches this tab. The session (and its ring buffer) stays alive for DetachedTTL.
func (a *Attachment) Close() {
	a.once.Do(func() {
		close(a.closed)
		a.session.mu.Lock()
		if a.session.attached == a {
			a.session.attached = nil
			a.session.detachedAt = a.session.now()
		}
		a.session.mu.Unlock()
	})
}

func (a *Attachment) push(p []byte) {
	if len(p) == 0 {
		return
	}
	select {
	case <-a.closed:
		return
	default:
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	a.mu.Lock()
	dropped := a.dropped
	a.dropped = 0
	a.mu.Unlock()
	select {
	case a.out <- Event{Data: cp, Dropped: dropped}:
	default: // this client is too slow: drop only its backlog (never the ring buffer)
		a.mu.Lock()
		a.dropped += len(cp)
		a.mu.Unlock()
	}
}

func (a *Attachment) pushExit(code int) {
	select {
	case a.out <- Event{Exit: true, ExitCode: code}:
	default:
	}
}

// Session is one PTY with its ring buffer and (at most) one attached tab.
type Session struct {
	ID        string
	Owner     string
	CreatedAt time.Time

	pty  Pty
	ring *ring
	in   chan []byte
	done chan struct{}

	now func() time.Time

	mu           sync.Mutex
	attached     *Attachment
	rec          *recorder
	detachedAt   time.Time
	lastActivity time.Time
	cols, rows   uint16
	exited       bool
	exitCode     int
	closed       bool
}

// Manager owns every session of the process.
type Manager struct {
	sp     Spawner
	log    *slog.Logger
	cfg    Config
	now    func() time.Time
	mu     sync.Mutex
	byID   map[string]*Session
	closed bool
}

// New creates a manager. sp must not be nil; the caller starts Run and calls Close on shutdown.
func New(sp Spawner, log *slog.Logger, cfg Config) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{sp: sp, log: log, cfg: cfg.withDefaults(), now: time.Now, byID: map[string]*Session{}}
}

// Create starts a new shell for owner and registers it, running it as the Linux account of the same name.
func (m *Manager) Create(ctx context.Context, owner string, cols, rows uint16) (Info, error) {
	return m.CreateAs(ctx, owner, owner, cols, rows)
}

// CreateAs starts a new shell owned by owner and running as the Linux account runAs: a Yubeos account may be mapped to a
// Linux account with a different name, and the shell must still be that account's.
func (m *Manager) CreateAs(ctx context.Context, owner, runAs string, cols, rows uint16) (Info, error) {
	if owner == "" {
		return Info{}, ErrForbidden
	}
	if cols == 0 || cols > 1000 {
		cols = m.cfg.Cols
	}
	if rows == 0 || rows > 1000 {
		rows = m.cfg.Rows
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Info{}, ErrTooMany
	}
	active, total := 0, 0
	for _, s := range m.byID {
		total++
		if s.Owner == owner && !s.isFinished() {
			active++
		}
	}
	m.mu.Unlock()
	if total >= m.cfg.MaxTotal || active >= m.cfg.MaxPerUser {
		return Info{}, ErrTooMany
	}

	p, err := m.sp.Spawn(ctx, SpawnRequest{User: runAs, Shell: "", Cols: cols, Rows: rows})
	if err != nil {
		return Info{}, err
	}
	now := m.now()
	s := &Session{
		ID: newID(), Owner: owner, CreatedAt: now, pty: p, ring: newRing(m.cfg.RingBytes),
		in: make(chan []byte, inputQueue), done: make(chan struct{}), now: m.now,
		detachedAt: now, lastActivity: now, cols: cols, rows: rows,
	}
	if m.cfg.Record && m.cfg.RecordDir != "" {
		rec, path, rerr := newRecorder(m.cfg.RecordDir, s.ID, cols, rows)
		if rerr != nil {
			m.log.Warn("terminal: session recording could not start", "id", s.ID, "owner", owner, "err", rerr)
		} else {
			s.rec = rec
			m.log.Info("terminal: session recording started", "id", s.ID, "owner", owner, "path", path)
		}
	}
	go s.pump()
	go s.pumpInput()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		s.terminate()
		return Info{}, ErrTooMany
	}
	m.byID[s.ID] = s
	m.mu.Unlock()
	m.log.Info("terminal: session created", "id", s.ID, "owner", owner, "pid", p.Pid(), "cols", cols, "rows", rows)
	return s.info(""), nil
}

// List returns the caller's sessions (all owners when all is true: administrator only, decided by the API).
func (m *Manager) List(owner string, all bool) []Info {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.byID))
	for _, s := range m.byID {
		if all || s.Owner == owner {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()
	out := make([]Info, 0, len(sessions))
	for _, s := range sessions {
		name := ""
		if all {
			name = s.Owner
		}
		out = append(out, s.info(name))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Attach connects a tab to one of the caller's sessions, replaying the ring buffer.
func (m *Manager) Attach(id, owner string) (*Attachment, error) {
	s, err := m.get(id, owner)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.exited || s.closed {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	a := &Attachment{session: s, out: make(chan Event, outQueue), closed: make(chan struct{})}
	a.replay = s.ring.Snapshot()
	old := s.attached
	s.attached = a
	s.detachedAt = time.Time{}
	s.lastActivity = s.now()
	s.mu.Unlock()
	if old != nil { // one tab per session: a reload replaces the previous socket
		old.Close()
	}
	return a, nil
}

// Kill terminates one of the caller's sessions (administrators may kill any session).
func (m *Manager) Kill(id, owner string, admin bool) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if !admin && s.Owner != owner {
		m.mu.Unlock()
		return ErrForbidden
	}
	delete(m.byID, id)
	m.mu.Unlock()
	go s.terminate()
	return nil
}

// Run sweeps detached, idle and finished sessions until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.sweep()
		}
	}
}

func (m *Manager) sweep() {
	now := m.now()
	var dead []*Session
	m.mu.Lock()
	for id, s := range m.byID {
		s.mu.Lock()
		expired := s.exited || s.closed ||
			(s.attached == nil && now.Sub(s.detachedAt) >= m.cfg.DetachedTTL) ||
			(m.cfg.IdleTimeout > 0 && now.Sub(s.lastActivity) >= m.cfg.IdleTimeout)
		s.mu.Unlock()
		if expired {
			delete(m.byID, id)
			dead = append(dead, s)
		}
	}
	m.mu.Unlock()
	for _, s := range dead {
		m.log.Info("terminal: session reaped", "id", s.ID, "owner", s.Owner)
		go s.terminate()
	}
}

// Close terminates every session and refuses new ones.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*Session, 0, len(m.byID))
	for id, s := range m.byID {
		sessions = append(sessions, s)
		delete(m.byID, id)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.terminate()
	}
}

func (m *Manager) get(id, owner string) (*Session, error) {
	m.mu.Lock()
	s := m.byID[id]
	m.mu.Unlock()
	if s == nil {
		return nil, ErrNotFound
	}
	if s.Owner != owner {
		return nil, ErrForbidden
	}
	return s, nil
}

func (s *Session) info(owner string) Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Info{ID: s.ID, Owner: owner, CreatedAt: s.CreatedAt, LastActivity: s.lastActivity, Cols: s.cols,
		Rows: s.rows, Pid: s.pty.Pid(), Attached: s.attached != nil, Exited: s.exited}
}

func (s *Session) isFinished() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited || s.closed
}

func (s *Session) touch() {
	s.mu.Lock()
	s.lastActivity = s.now()
	s.mu.Unlock()
}

func (s *Session) pump() {
	buf := make([]byte, maxChunk)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.publish(buf[:n])
		}
		if err != nil {
			code := -1
			if ec, ok := s.pty.(exitCoder); ok {
				code = ec.ExitCode()
			}
			s.finish(code)
			return
		}
	}
}

func (s *Session) publish(p []byte) {
	s.mu.Lock()
	s.lastActivity = s.now()
	s.ring.Write(p)
	a, rec := s.attached, s.rec
	s.mu.Unlock()
	rec.output(p)
	if a != nil {
		a.push(p)
	}
}

func (s *Session) pumpInput() {
	for {
		select {
		case <-s.done:
			return
		case p := <-s.in:
			s.rec.input(p)
			if _, err := s.pty.Write(p); err != nil {
				return
			}
		}
	}
}

func (s *Session) finish(code int) {
	s.mu.Lock()
	if s.exited {
		s.mu.Unlock()
		return
	}
	s.exited, s.exitCode = true, code
	a := s.attached
	s.mu.Unlock()
	s.rec.Close()
	close(s.done)
	if a != nil {
		a.pushExit(code)
	}
}

func (s *Session) terminate() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	a := s.attached
	s.attached = nil
	s.mu.Unlock()
	if a != nil {
		a.Close()
	}
	s.pty.Terminate(2 * time.Second)
	_ = s.pty.Close()
	s.finish(-1)
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b)
}

// ring is a fixed-size circular byte buffer holding the last N bytes of output.
type ring struct {
	buf   []byte
	pos   int
	count uint64
}

func newRing(size int) *ring { return &ring{buf: make([]byte, size)} }

func (r *ring) Write(p []byte) {
	for len(p) > 0 {
		n := copy(r.buf[r.pos:], p)
		r.pos = (r.pos + n) % len(r.buf)
		r.count += uint64(n)
		p = p[n:]
	}
}

// Snapshot returns the buffered bytes in order (at most len(buf)).
func (r *ring) Snapshot() []byte {
	size := len(r.buf)
	n := int(r.count)
	if n > size {
		n = size
	}
	out := make([]byte, n)
	start := (r.pos - n + size) % size
	copied := copy(out, r.buf[start:])
	if copied < n {
		copy(out[copied:], r.buf[:n-copied])
	}
	return out
}
