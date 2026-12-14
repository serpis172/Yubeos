package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/problem"
)

// registerEvents wires the event stream (docs/ROADMAP.md A-20). Like /ws/metrics it needs a session, counts against the
// per-account WebSocket limit, and re-checks the session every 30 s so a logout or a lockdown closes it.
func (s *Server) registerEvents(mux *http.ServeMux) {
	mux.Handle("GET /ws/events", s.require(RoleUser, s.eventsWS))
}

// publishEvent tells every open tab that something changed. A daemon without a hub — a test, or a build that predates
// A-20 — simply skips the announcement; the client keeps its polling.
func (s *Server) publishEvent(topic string, data any) {
	if s.opts.Events != nil {
		s.opts.Events.Publish(topic, data)
	}
}

func (s *Server) eventsWS(w http.ResponseWriter, r *http.Request) {
	hub := s.opts.Events
	if hub == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "unavailable", "The event stream is not available", "")
		return
	}
	topics := splitList(r.URL.Query().Get("topics"))
	if len(topics) == 0 {
		topics = events.Known
	}
	for _, topic := range topics {
		if !events.Valid(topic) {
			problem.Write(w, r, http.StatusBadRequest, "validation", "Unknown topic", "use job, alert, addon or drift")
			return
		}
	}
	p, _ := PrincipalFrom(r.Context())
	if !s.ws.acquire(p.Username) {
		problem.Write(w, r, http.StatusTooManyRequests, "too-many-connections", "Too many live connections", "close other Yubeos tabs and retry")
		return
	}
	defer s.ws.release(p.Username)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsOriginPatterns(r)})
	if err != nil {
		return // Accept already answered
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())

	sub := hub.Subscribe(topics...)
	defer sub.Close()

	send := func(v any) bool {
		wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer cancel()
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		return conn.Write(wctx, websocket.MessageText, b) == nil
	}
	// The first frame tells the client the stream is open and which topics it gets: a page can then stop polling.
	if !send(map[string]any{"topic": "hello", "topics": topics}) {
		return
	}

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	check := time.NewTicker(wsRevalidate)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.C:
			if n := sub.TakeDropped(); n > 0 && !send(map[string]any{"topic": "dropped", "count": n}) {
				return
			}
			if !send(ev) {
				return
			}
		case <-ping.C:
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
		}
	}
}
