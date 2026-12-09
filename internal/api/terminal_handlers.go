package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/terminal"
)

// terminalIdleClose ends a WebSocket that has sent nothing for this long (the shell keeps running and can be
// re-attached: the browser sends {"t":"ping"} every 20 s).
const terminalIdleClose = 60 * time.Second

func (s *Server) registerTerminalRoutes(mux *http.ServeMux) {
	if s.opts.Terminal == nil {
		return // no terminal service configured: /api/v1/terminal/* stays a JSON 404
	}
	mux.Handle("GET /api/v1/terminal/sessions", s.require(RoleUser, s.terminalList))
	// Transcripts are admin-only, and their content needs a recent second factor: a recording is a secret-bearing
	// artefact (docs/modules/terminal.md §6).
	mux.Handle("GET /api/v1/terminal/recordings", s.require(RoleAdmin, s.terminalRecordings))
	mux.Handle("GET /api/v1/terminal/recordings/{name}", s.require(RoleAdmin, s.terminalRecording, stepUp()))
	mux.Handle("POST /api/v1/terminal/sessions", s.require(RoleUser, s.terminalCreate, stepUpIfRemote()))
	mux.Handle("DELETE /api/v1/terminal/sessions/{id}", s.require(RoleUser, s.terminalKill, stepUpIfRemote()))
	mux.Handle("GET /ws/terminal/{id}", s.require(RoleUser, s.terminalWS, stepUpIfRemote()))
}

// terminalAllowed: administrators always; other users only with terminal.allowUsers (docs/modules/terminal.md §1).
func (s *Server) terminalAllowed(p Principal) bool {
	return p.Role == RoleAdmin || s.opts.Config.Terminal.AllowUsers
}

func (s *Server) terminalList(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !s.terminalAllowed(p) {
		problem.Forbidden(w, r, "terminal access is disabled for non-administrators")
		return
	}
	all := p.Role == RoleAdmin && r.URL.Query().Get("all") == "1"
	items := s.opts.Terminal.List(p.Username, all)
	if items == nil {
		items = []terminal.Info{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) terminalRecordings(w http.ResponseWriter, r *http.Request) {
	items, err := s.opts.Terminal.Recordings()
	if err != nil {
		s.opts.Log.Error("terminal recordings", "err", err, "reqId", RequestID(r.Context()))
		problem.Internal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "enabled": s.opts.Config.Terminal.RecordSessions})
}

// terminalRecording serves one transcript as asciicast v2 with the keystroke events removed.
func (s *Server) terminalRecording(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	f, info, err := s.opts.Terminal.OpenRecording(name)
	if err != nil {
		problem.NotFound(w, r)
		return
	}
	defer f.Close()
	p, _ := PrincipalFrom(r.Context())
	c := s.client(r)
	s.opts.Log.Info("audit", "audit", true, "action", "terminal.recording.read", "result", "ok", "actor", p.Username,
		"target", name, "ip", c.IP, "reqId", RequestID(r.Context()))
	w.Header().Set("Content-Type", "application/x-asciicast")
	w.Header().Set("Content-Disposition", contentDisposition("inline", name))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := terminal.WriteOutputOnly(w, f, terminal.MaxRecordingBytes); err != nil {
		s.opts.Log.Warn("recording stream ended early", "name", info.Name(), "err", err, "reqId", RequestID(r.Context()))
	}
}

func (s *Server) terminalCreate(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !s.terminalAllowed(p) {
		problem.Forbidden(w, r, "terminal access is disabled for non-administrators")
		return
	}
	// The shell runs as a Linux account: an account that exists only in Yubeos has none until an administrator maps one
	// (docs/AUTHENTICATION.md §9). Demo mode has no accounts at all and keeps its local shell.
	if !s.opts.Demo && p.LinuxUser == "" {
		problem.Write(w, r, http.StatusForbidden, "linux-identity-required", "This account has no Linux account",
			"the terminal runs as a Linux account: map one to this Yubeos account in Settings → Access")
		return
	}
	var req struct {
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	runAs := p.LinuxUser
	if runAs == "" {
		runAs = p.Username
	}
	info, err := s.opts.Terminal.CreateAs(r.Context(), p.Username, runAs, req.Cols, req.Rows)
	switch {
	case errors.Is(err, terminal.ErrTooMany):
		problem.Write(w, r, http.StatusTooManyRequests, "too-many-sessions", "Too many terminal sessions",
			"close a tab or wait for an idle session to expire")
	case err != nil:
		s.opts.Log.Error("terminal create", "err", err, "actor", p.Username)
		problem.Write(w, r, http.StatusServiceUnavailable, "terminal-unavailable", "Cannot start a shell",
			"the privileged helper is not reachable or refused the session")
	default:
		c := s.client(r)
		s.opts.Log.Info("audit", "audit", true, "action", "terminal.open", "result", "ok", "actor", p.Username,
			"target", info.ID, "ip", c.IP, "reqId", RequestID(r.Context()))
		writeJSON(w, http.StatusCreated, info)
	}
}

func (s *Server) terminalKill(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !s.terminalAllowed(p) {
		problem.Forbidden(w, r, "terminal access is disabled for non-administrators")
		return
	}
	id := r.PathValue("id")
	err := s.opts.Terminal.Kill(id, p.Username, p.Role == RoleAdmin)
	switch {
	case errors.Is(err, terminal.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, terminal.ErrForbidden):
		problem.Forbidden(w, r, "this session belongs to another user")
	case err != nil:
		problem.Internal(w, r)
	default:
		c := s.client(r)
		s.opts.Log.Info("audit", "audit", true, "action", "terminal.close", "result", "ok", "actor", p.Username,
			"target", id, "ip", c.IP, "reqId", RequestID(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	}
}

// terminalWS bridges /ws/terminal/{id} to the session (docs/modules/terminal.md §2): binary frames are raw PTY
// bytes in both directions, text frames carry resize/ping/replay/exit notifications.
func (s *Server) terminalWS(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !s.terminalAllowed(p) {
		problem.Forbidden(w, r, "terminal access is disabled for non-administrators")
		return
	}
	at, err := s.opts.Terminal.Attach(r.PathValue("id"), p.Username)
	switch {
	case errors.Is(err, terminal.ErrNotFound):
		problem.NotFound(w, r)
		return
	case errors.Is(err, terminal.ErrForbidden):
		problem.Forbidden(w, r, "this session belongs to another user")
		return
	case err != nil:
		problem.Internal(w, r)
		return
	}
	defer at.Close()

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsOriginPatterns(r)})
	if err != nil {
		return // Accept already answered (bad origin, not an upgrade request, …)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20) // paste/IME bursts; the protocol caps frames at 1 MiB
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	c := s.client(r)
	s.opts.Log.Info("audit", "audit", true, "action", "terminal.attach", "result", "ok", "actor", p.Username,
		"target", r.PathValue("id"), "ip", c.IP, "reqId", RequestID(r.Context()))

	sendJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}
	writeBinary := func(p []byte) error {
		wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer cancel()
		return conn.Write(wctx, websocket.MessageBinary, p)
	}

	// Re-attach contract: announce the replay, then send the buffered bytes; the client resets its terminal
	// before writing them, so a reconnect never duplicates text.
	replay := at.Replay()
	if err := sendJSON(map[string]any{"t": "replay", "bytes": len(replay)}); err != nil {
		return
	}
	if len(replay) > 0 && writeBinary(replay) != nil {
		return
	}

	var lastInput atomic.Int64
	lastInput.Store(time.Now().UnixNano())
	var wantPong atomic.Bool

	go func() { // reader: keystrokes and control frames
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			lastInput.Store(time.Now().UnixNano())
			switch typ {
			case websocket.MessageBinary:
				at.Write(data) // a full input queue drops keystrokes rather than blocking the shell
			case websocket.MessageText:
				var ctl struct {
					T    string `json:"t"`
					Cols uint16 `json:"cols"`
					Rows uint16 `json:"rows"`
				}
				if json.Unmarshal(data, &ctl) != nil {
					continue
				}
				switch ctl.T {
				case "resize":
					if ctl.Cols > 0 && ctl.Rows > 0 && ctl.Cols <= 1000 && ctl.Rows <= 1000 {
						if err := at.Resize(ctl.Cols, ctl.Rows); err != nil {
							return
						}
					}
				case "ping":
					wantPong.Store(true)
				}
			}
		}
	}()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	check := time.NewTicker(wsRevalidate)
	defer check.Stop()
	silence := time.NewTicker(10 * time.Second)
	defer silence.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-at.Closed():
			_ = conn.Close(websocket.StatusNormalClosure, "session closed")
			return
		case ev, ok := <-at.Events():
			if !ok {
				return
			}
			if ev.Dropped > 0 {
				if err := sendJSON(map[string]any{"t": "dropped", "bytes": ev.Dropped}); err != nil {
					return
				}
			}
			if len(ev.Data) > 0 && writeBinary(ev.Data) != nil {
				return
			}
			if ev.Exit {
				_ = sendJSON(map[string]any{"t": "exit", "code": ev.ExitCode})
				_ = conn.Close(websocket.StatusNormalClosure, "shell exited")
				return
			}
		case <-ping.C:
			if wantPong.Swap(false) {
				if err := sendJSON(map[string]string{"t": "pong"}); err != nil {
					return
				}
			}
			pctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case <-check.C:
			if !s.wsStillAllowed(ctx, r, p) {
				_ = conn.Close(websocket.StatusPolicyViolation, "session ended")
				return
			}
		case <-silence.C:
			if time.Since(time.Unix(0, lastInput.Load())) > terminalIdleClose {
				_ = conn.Close(websocket.StatusPolicyViolation, "idle")
				return
			}
		}
	}
}
