package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/vms"
)

// newVMConsoleServer builds the handlers without the middleware chain, so each test can choose the principal that
// reaches them (demo mode always signs in as the same fake admin, which cannot model "another user").
func newVMConsoleServer(t *testing.T) (*Server, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	s := &Server{
		opts: Options{
			Config: config.Default(),
			Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
			Demo:   true,
			VMs:    &vms.Service{B: vms.NewMock()},
			Clock:  clk,
		},
		cls:   &netx.Classifier{},
		start: clk.Now(),
	}
	t.Cleanup(func() {
		s.vmConsMu.Lock()
		defer s.vmConsMu.Unlock()
		for id, entry := range s.vmCons {
			_ = entry.con.Close()
			delete(s.vmCons, id)
		}
	})
	return s, clk
}

func withPrincipal(r *http.Request, user string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), keyPrincipal, Principal{Username: user, Role: RoleAdmin}))
}

// openConsoleTicket calls the POST handler as user and returns the status and the ticket id.
func openConsoleTicket(t *testing.T, s *Server, user, vm string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vms/"+vm+"/console", nil)
	req.SetPathValue("name", vm)
	rec := httptest.NewRecorder()
	s.vmConsoleOpen(rec, withPrincipal(req, user))
	var body struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.ID
}

// consoleSocket starts a test server whose WebSocket route authenticates as user.
func consoleSocket(t *testing.T, s *Server, user string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", strings.TrimPrefix(r.URL.Path, "/ws/vms/console/"))
		s.vmConsoleWS(w, withPrincipal(r, user))
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/vms/console/"
}

func dialConsole(t *testing.T, base, id string) (*websocket.Conn, context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, _, err := websocket.Dial(ctx, base+id, nil)
	if err != nil {
		cancel()
		t.Fatalf("dial: %v", err)
	}
	return conn, ctx, cancel
}

// readCloseStatus reads until the socket closes and returns its status code.
func readCloseStatus(t *testing.T, conn *websocket.Conn, ctx context.Context) websocket.StatusCode {
	t.Helper()
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			code := websocket.CloseStatus(err)
			if code == -1 {
				t.Fatalf("expected a close frame, got %v", err)
			}
			return code
		}
	}
}

func TestVMConsoleTicketAttachesAndIsSingleUse(t *testing.T) {
	s, _ := newVMConsoleServer(t)
	code, id := openConsoleTicket(t, s, "alice", "media-server")
	if code != http.StatusCreated || id == "" {
		t.Fatalf("ticket: status=%d id=%q body should carry an id", code, id)
	}

	base := consoleSocket(t, s, "alice")
	conn, ctx, cancel := dialConsole(t, base, id)
	defer cancel()
	defer conn.CloseNow()

	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read banner: %v", err)
	}
	if typ != websocket.MessageBinary || !strings.Contains(string(data), "demo console") {
		t.Fatalf("first frame = %d %q", typ, data)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "bye")

	// The same ticket must not attach twice.
	again, ctx2, cancel2 := dialConsole(t, base, id)
	defer cancel2()
	defer again.CloseNow()
	if got := readCloseStatus(t, again, ctx2); got != websocket.StatusPolicyViolation {
		t.Fatalf("second attach close status = %d, want %d", got, websocket.StatusPolicyViolation)
	}
}

func TestVMConsoleTicketExpires(t *testing.T) {
	s, clk := newVMConsoleServer(t)
	code, id := openConsoleTicket(t, s, "alice", "media-server")
	if code != http.StatusCreated || id == "" {
		t.Fatalf("ticket: status=%d id=%q", code, id)
	}
	clk.Advance(vmConsoleTTL + time.Second)

	base := consoleSocket(t, s, "alice")
	conn, ctx, cancel := dialConsole(t, base, id)
	defer cancel()
	defer conn.CloseNow()
	if got := readCloseStatus(t, conn, ctx); got != websocket.StatusPolicyViolation {
		t.Fatalf("expired ticket close status = %d, want %d", got, websocket.StatusPolicyViolation)
	}
}

func TestVMConsoleTicketBelongsToItsOwner(t *testing.T) {
	s, _ := newVMConsoleServer(t)
	code, id := openConsoleTicket(t, s, "alice", "media-server")
	if code != http.StatusCreated || id == "" {
		t.Fatalf("ticket: status=%d id=%q", code, id)
	}
	base := consoleSocket(t, s, "alice") // same server, different principal below
	bobBase := consoleSocket(t, s, "bob")

	conn, ctx, cancel := dialConsole(t, bobBase, id)
	defer cancel()
	defer conn.CloseNow()
	if got := readCloseStatus(t, conn, ctx); got != websocket.StatusPolicyViolation {
		t.Fatalf("foreign owner close status = %d, want %d", got, websocket.StatusPolicyViolation)
	}

	// The failed attempt consumed the ticket: the real owner can no longer attach.
	owner, ctx2, cancel2 := dialConsole(t, base, id)
	defer cancel2()
	defer owner.CloseNow()
	if got := readCloseStatus(t, owner, ctx2); got != websocket.StatusPolicyViolation {
		t.Fatalf("owner after foreign attempt close status = %d, want %d", got, websocket.StatusPolicyViolation)
	}
}

func TestVMConsoleOpenRejectsUnknownAndStoppedMachines(t *testing.T) {
	s, _ := newVMConsoleServer(t)
	if code, _ := openConsoleTicket(t, s, "alice", "missing-vm"); code != http.StatusNotFound {
		t.Fatalf("unknown machine status = %d, want 404", code)
	}
	if code, _ := openConsoleTicket(t, s, "alice", "dev-sandbox"); code != http.StatusUnprocessableEntity {
		t.Fatalf("stopped machine status = %d, want 422", code)
	}
}

func TestVMConsolePendingTicketsAreCapped(t *testing.T) {
	s, _ := newVMConsoleServer(t)
	for i := 0; i < maxVMConsoles; i++ {
		if code, id := openConsoleTicket(t, s, "alice", "media-server"); code != http.StatusCreated || id == "" {
			t.Fatalf("ticket %d: status=%d id=%q", i, code, id)
		}
	}
	if code, _ := openConsoleTicket(t, s, "alice", "media-server"); code != http.StatusTooManyRequests {
		t.Fatalf("over-cap ticket status = %d, want 429", code)
	}
}
