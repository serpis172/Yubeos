// Package events is the bus behind GET /ws/events (docs/ROADMAP.md A-20, docs/API.md §3). Modules publish a small
// JSON event when something changes — a job, an alert, an add-on, a config drift — and every open tab follows it on one
// WebSocket instead of polling each endpoint. Polling stays as the fallback: an event is a hint to re-read the API, not
// a replacement for it, so a dropped frame costs one refresh interval and never a wrong number.
package events

import (
	"sync"
	"sync/atomic"
)

// Topics a client may subscribe to.
const (
	TopicJob   = "job"
	TopicAlert = "alert"
	TopicAddon = "addon"
	TopicDrift = "drift"
)

// Known lists every topic, in the order the API documents them. Subscribing to none means all of them.
var Known = []string{TopicJob, TopicAlert, TopicAddon, TopicDrift}

// Valid reports whether a client may ask for this topic.
func Valid(topic string) bool {
	for _, t := range Known {
		if t == topic {
			return true
		}
	}
	return false
}

// Event is one frame: the topic and the payload the module chose (usually the changed object, so a client can update a
// row without a second request).
type Event struct {
	Topic string `json:"topic"`
	Data  any    `json:"data,omitempty"`
}

// queue is the per-subscriber buffer. A writer never blocks on a slow browser: a full queue drops the oldest frame and
// the subscriber sees the count.
const queue = 32

// Hub fans one publish out to every subscriber of that topic.
type Hub struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// NewHub returns a hub with no subscriber.
func NewHub() *Hub { return &Hub{subs: map[*Subscription]struct{}{}} }

// Subscription is one open WebSocket. Read from C until it is closed by the caller; Close only unsubscribes, so a
// publish that is running concurrently can never write to a closed channel.
type Subscription struct {
	C       chan Event
	hub     *Hub
	topics  map[string]bool
	dropped atomic.Int64
}

// Subscribe returns a subscription for the given topics; no topic means all of Known.
func (h *Hub) Subscribe(topics ...string) *Subscription {
	if len(topics) == 0 {
		topics = Known
	}
	s := &Subscription{C: make(chan Event, queue), hub: h, topics: make(map[string]bool, len(topics))}
	for _, t := range topics {
		s.topics[t] = true
	}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Topics lists the topics of this subscription, in no particular order.
func (s *Subscription) Topics() []string {
	out := make([]string, 0, len(s.topics))
	for t := range s.topics {
		out = append(out, t)
	}
	return out
}

// TakeDropped returns the frames dropped since the last call and resets the counter.
func (s *Subscription) TakeDropped() int64 { return s.dropped.Swap(0) }

// Close removes the subscription from the hub. It may be called more than once.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	delete(s.hub.subs, s)
	s.hub.mu.Unlock()
}

// Publish sends one event to every subscriber of its topic. It never blocks: a full queue drops the frame.
func (h *Hub) Publish(topic string, data any) {
	ev := Event{Topic: topic, Data: data}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if !s.topics[topic] {
			continue
		}
		// The oldest frame goes, not the newest: a client that fell behind still gets the most recent state.
		select {
		case s.C <- ev:
		default:
			select {
			case <-s.C:
			default:
			}
			select {
			case s.C <- ev:
			default:
			}
			s.dropped.Add(1)
		}
	}
}

// Subscribers reports how many subscriptions are open (tests and the status page).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}
