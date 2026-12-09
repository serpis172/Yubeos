package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/vms"
)

// vmConsoleEntry is a console PTY opened by POST /vms/{name}/console and not yet attached to a WebSocket.
type vmConsoleEntry struct {
	owner string
	vm    string
	at    time.Time
	con   vms.Console
}

const (
	// vmConsoleTTL is how long a ticket (and its PTY) waits for the WebSocket that will use it.
	vmConsoleTTL = 2 * time.Minute
	// maxVMConsoles bounds the tickets waiting for a socket in this process.
	maxVMConsoles = 16
)

// vmConsoleOpen is the step-up gate: it opens `virsh console` and returns the ticket the WebSocket needs.
// A WebSocket cannot read a 403, so the step-up check has to happen on a normal request.
func (s *Server) vmConsoleOpen(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	if s.pendingConsoles() >= maxVMConsoles {
		problem.Write(w, r, http.StatusTooManyRequests, "too-many-consoles", "Too many consoles are waiting to attach",
			"close unused console windows and try again")
		return
	}
	name := r.PathValue("name")
	con, err := svc.Console(r.Context(), name, 120, 32)
	if err != nil {
		s.writeVMError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	id := randomConsoleID()
	if !s.storeConsole(id, &vmConsoleEntry{owner: p.Username, vm: name, at: s.now(), con: con}) {
		// Two opens raced past the fast-path check: the cap is enforced again under the lock.
		_ = con.Close()
		problem.Write(w, r, http.StatusTooManyRequests, "too-many-consoles", "Too many consoles are waiting to attach",
			"close unused console windows and try again")
		return
	}
	c := s.client(r)
	s.opts.Log.Info("audit", "audit", true, "action", "vm.console.open", "result", "ok", "actor", p.Username,
		"target", name, "ip", c.IP, "reqId", RequestID(r.Context()))
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "cols": 120, "rows": 32})
}

// vmConsoleWS attaches /ws/vms/console/{id} to the console opened by vmConsoleOpen. Binary frames are raw bytes;
// text frames carry {"t":"resize"}. Closing the socket ends `virsh console` through the helper.
func (s *Server) vmConsoleWS(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	entry := s.takeConsole(r.PathValue("id"))
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsOriginPatterns(r)})
	if err != nil {
		if entry != nil {
			_ = entry.con.Close()
		}
		return // Accept already answered
	}
	defer conn.CloseNow()
	if entry == nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "console not found")
		return
	}
	if entry.owner != p.Username {
		_ = entry.con.Close()
		_ = conn.Close(websocket.StatusPolicyViolation, "this console belongs to another user")
		return
	}
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer entry.con.Close()

	c := s.client(r)
	s.opts.Log.Info("audit", "audit", true, "action", "vm.console", "result", "ok", "actor", p.Username,
		"target", entry.vm, "ip", c.IP, "reqId", RequestID(r.Context()))

	go func() { // reader: keystrokes and resize control frames
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			switch typ {
			case websocket.MessageBinary:
				if _, err := entry.con.Write(data); err != nil {
					return
				}
			case websocket.MessageText:
				var ctl struct {
					T    string `json:"t"`
					Cols uint16 `json:"cols"`
					Rows uint16 `json:"rows"`
				}
				if json.Unmarshal(data, &ctl) != nil {
					continue
				}
				if ctl.T == "resize" && ctl.Cols > 0 && ctl.Rows > 0 && ctl.Cols <= 1000 && ctl.Rows <= 1000 {
					_ = entry.con.Resize(ctl.Cols, ctl.Rows)
				}
			}
		}
	}()

	type chunk struct {
		data []byte
		err  error
	}
	out := make(chan chunk, 8)
	go func() { // console → channel (the writer loop owns conn.Write)
		buf := make([]byte, 16<<10)
		for {
			n, err := entry.con.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case out <- chunk{data: cp}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case out <- chunk{err: err}:
				case <-ctx.Done():
				}
				return
			}
		}
	}()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ch := <-out:
			if ch.err != nil {
				_ = conn.Close(websocket.StatusNormalClosure, "console closed")
				return
			}
			wctx, wcancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Write(wctx, websocket.MessageBinary, ch.data)
			wcancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) now() time.Time {
	if s.opts.Clock != nil {
		return s.opts.Clock.Now()
	}
	return time.Now()
}

func (s *Server) pendingConsoles() int {
	s.vmConsMu.Lock()
	defer s.vmConsMu.Unlock()
	return len(s.vmCons)
}

// storeConsole registers a ticket and arms a timer that closes its PTY if no socket ever attaches. Without the
// timer an abandoned ticket would keep `virsh console` (and its PTY) alive indefinitely.
func (s *Server) storeConsole(id string, e *vmConsoleEntry) bool {
	s.vmConsMu.Lock()
	if s.vmCons == nil {
		s.vmCons = map[string]*vmConsoleEntry{}
	}
	if len(s.vmCons) >= maxVMConsoles {
		s.vmConsMu.Unlock()
		return false
	}
	s.vmCons[id] = e
	s.vmConsMu.Unlock()
	time.AfterFunc(vmConsoleTTL, func() { s.dropConsole(id) })
	return true
}

func (s *Server) takeConsole(id string) *vmConsoleEntry {
	s.vmConsMu.Lock()
	entry := s.vmCons[id]
	delete(s.vmCons, id)
	s.vmConsMu.Unlock()
	if entry == nil {
		return nil
	}
	if s.now().Sub(entry.at) > vmConsoleTTL {
		_ = entry.con.Close()
		return nil
	}
	return entry
}

func (s *Server) dropConsole(id string) {
	s.vmConsMu.Lock()
	entry := s.vmCons[id]
	delete(s.vmCons, id)
	s.vmConsMu.Unlock()
	if entry != nil {
		_ = entry.con.Close()
	}
}

func randomConsoleID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))[:32]
	}
	return hex.EncodeToString(b)
}
