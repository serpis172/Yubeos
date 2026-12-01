package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/vms"
)

// vmConsoleEntry is a console PTY opened by POST /vms/{name}/console and not yet attached to a WebSocket.
type vmConsoleEntry struct {
	owner string
	vm    string
	at    time.Time
	con   vms.Console
}

// vmConsoleTTL bounds how long an opened console waits for its socket; the sweep closes the PTY otherwise.
const vmConsoleTTL = 2 * time.Minute

// vmConsoleOpen is the step-up gate: it opens `virsh console` and returns the ticket the WebSocket needs.
// A WebSocket cannot read a 403, so the step-up check has to happen on a normal request.
func (s *Server) vmConsoleOpen(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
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
	s.storeConsole(id, &vmConsoleEntry{owner: p.Username, vm: name, at: time.Now(), con: con})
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
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsOriginPatterns()})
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

func (s *Server) storeConsole(id string, e *vmConsoleEntry) {
	s.vmConsMu.Lock()
	defer s.vmConsMu.Unlock()
	if s.vmCons == nil {
		s.vmCons = map[string]*vmConsoleEntry{}
	}
	for oldID, old := range s.vmCons {
		if time.Since(old.at) > vmConsoleTTL {
			delete(s.vmCons, oldID)
			go old.con.Close()
		}
	}
	s.vmCons[id] = e
}

func (s *Server) takeConsole(id string) *vmConsoleEntry {
	s.vmConsMu.Lock()
	defer s.vmConsMu.Unlock()
	entry := s.vmCons[id]
	delete(s.vmCons, id)
	if entry != nil && time.Since(entry.at) > vmConsoleTTL {
		_ = entry.con.Close()
		return nil
	}
	return entry
}

func randomConsoleID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))[:32]
	}
	return hex.EncodeToString(b)
}
