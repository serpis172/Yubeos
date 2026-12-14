package events

import (
	"testing"
)

func TestValid(t *testing.T) {
	for _, topic := range Known {
		if !Valid(topic) {
			t.Fatalf("Known topic %q is not valid", topic)
		}
	}
	for _, topic := range []string{"", "jobs", "JOB", "metrics"} {
		if Valid(topic) {
			t.Fatalf("unknown topic %q accepted", topic)
		}
	}
}

func TestPublishReachesOnlySubscribedTopics(t *testing.T) {
	h := NewHub()
	jobs := h.Subscribe(TopicJob)
	all := h.Subscribe()
	if got := h.Subscribers(); got != 2 {
		t.Fatalf("subscribers = %d", got)
	}
	h.Publish(TopicJob, map[string]string{"id": "a"})

	ev := <-jobs.C
	if ev.Topic != TopicJob {
		t.Fatalf("topic = %q", ev.Topic)
	}
	if m, ok := ev.Data.(map[string]string); !ok || m["id"] != "a" {
		t.Fatalf("payload = %#v", ev.Data)
	}
	if ev := <-all.C; ev.Topic != TopicJob {
		t.Fatalf("an all-topics subscription must see the job event, got %q", ev.Topic)
	}

	h.Publish(TopicAlert, nil)
	select {
	case ev := <-jobs.C:
		t.Fatalf("a job subscriber received %q", ev.Topic)
	default:
	}
	if ev := <-all.C; ev.Topic != TopicAlert {
		t.Fatalf("all-topics subscription got %q", ev.Topic)
	}
}

func TestCloseUnsubscribes(t *testing.T) {
	h := NewHub()
	s := h.Subscribe(TopicJob)
	s.Close()
	s.Close() // idempotent
	if got := h.Subscribers(); got != 0 {
		t.Fatalf("subscribers after close = %d", got)
	}
	h.Publish(TopicJob, nil) // must not panic or block
	select {
	case <-s.C:
		t.Fatal("a closed subscription still receives frames")
	default:
	}
}

func TestSubscriptionsKeepTheirOwnTopics(t *testing.T) {
	h := NewHub()
	s := h.Subscribe(TopicDrift, TopicAddon)
	got := map[string]bool{}
	for _, topic := range s.Topics() {
		got[topic] = true
	}
	if len(got) != 2 || !got[TopicDrift] || !got[TopicAddon] {
		t.Fatalf("topics = %v", s.Topics())
	}
}

// A slow reader must not block the publisher or the other subscribers: the oldest frame goes and the count says so.
func TestFullQueueDropsTheOldestFrame(t *testing.T) {
	h := NewHub()
	slow := h.Subscribe(TopicJob)
	for i := 0; i < queue+8; i++ {
		h.Publish(TopicJob, i)
	}
	if n := slow.TakeDropped(); n != 8 {
		t.Fatalf("dropped = %d, want 8", n)
	}
	if n := slow.TakeDropped(); n != 0 {
		t.Fatalf("TakeDropped must reset, got %d", n)
	}
	if len(slow.C) != queue {
		t.Fatalf("queue length = %d, want %d", len(slow.C), queue)
	}
	first := (<-slow.C).Data.(int)
	if first != 8 {
		t.Fatalf("the oldest frames must go first, first kept = %d", first)
	}
}
