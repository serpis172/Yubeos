package api

import (
	"testing"

	"github.com/coder/websocket"
	"github.com/serpis172/Yubeos/internal/events"
)

func TestEventsWSRequiresLoginAndValidTopics(t *testing.T) {
	f := newFlow(t, "none", nil)
	f.enrol("bob", flowPW)

	if _, resp, err := f.wsDial(t, "/ws/events", nil); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("anonymous: err=%v resp=%v", err, resp)
	}
	s := f.mustSignIn("bob")
	if _, resp, err := f.wsDial(t, "/ws/events?topics=jobs", cookieHdr(s)); err == nil || resp == nil || resp.StatusCode != 400 {
		t.Fatalf("unknown topic must be refused with 400, got err=%v resp=%v", err, resp)
	}
}

func TestEventsWSForwardsOnlySubscribedTopics(t *testing.T) {
	f := newFlow(t, "none", nil)
	f.enrol("bob", flowPW)
	s := f.mustSignIn("bob")

	c, _, err := f.wsDial(t, "/ws/events?topics=job", cookieHdr(s))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() {
		_ = c.Close(websocket.StatusNormalClosure, "bye")
	})

	hello := readFrame(t, c)
	if hello["topic"] != "hello" {
		t.Fatalf("first frame = %#v, want a hello", hello)
	}
	if topics, ok := hello["topics"].([]any); !ok || len(topics) != 1 || topics[0] != events.TopicJob {
		t.Fatalf("hello lists %#v", hello["topics"])
	}

	// A publish reaches the socket with no request from the client: this is the whole point of A-20.
	f.ev.Publish(events.TopicJob, map[string]string{"id": "j1", "state": "running"})
	fr := readFrame(t, c)
	if fr["topic"] != events.TopicJob {
		t.Fatalf("frame topic = %v", fr["topic"])
	}
	data, ok := fr["data"].(map[string]any)
	if !ok || data["id"] != "j1" || data["state"] != "running" {
		t.Fatalf("frame data = %#v", fr["data"])
	}

	// An alert is not a job: a job-only subscriber must not see it, and the next frame is the second job.
	f.ev.Publish(events.TopicAlert, map[string]string{"id": "a1"})
	f.ev.Publish(events.TopicJob, map[string]string{"id": "j2"})
	fr = readFrame(t, c)
	if data, ok := fr["data"].(map[string]any); !ok || data["id"] != "j2" {
		t.Fatalf("after an alert frame the next job must arrive, got %#v", fr)
	}
}

func TestEventsWSDefaultsToEveryTopic(t *testing.T) {
	f := newFlow(t, "none", nil)
	f.enrol("bob", flowPW)
	s := f.mustSignIn("bob")
	c, _, err := f.wsDial(t, "/ws/events", cookieHdr(s))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(websocket.StatusNormalClosure, "bye") })
	hello := readFrame(t, c)
	if topics, ok := hello["topics"].([]any); !ok || len(topics) != len(events.Known) {
		t.Fatalf("a socket without ?topics must get every topic, got %#v", hello["topics"])
	}
	for _, topic := range events.Known {
		f.ev.Publish(topic, map[string]string{"topic": topic})
		fr := readFrame(t, c)
		if fr["topic"] != topic {
			t.Fatalf("frame topic = %v, want %s", fr["topic"], topic)
		}
	}
}
