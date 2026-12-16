package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/shares"
)

func waitEvent(t *testing.T, sub *events.Subscription, topic string) events.Event {
	t.Helper()
	select {
	case ev := <-sub.C:
		if ev.Topic != topic {
			t.Fatalf("event topic = %q, want %q", ev.Topic, topic)
		}
		return ev
	case <-time.After(time.Second):
		t.Fatalf("no %q event was published", topic)
		return events.Event{}
	}
}

func TestAddonActionsPublishAddonTopic(t *testing.T) {
	f := newFlow(t, "none", nil, func(o *Options) {
		o.AddonsMgr = &addons.Manager{Dir: t.TempDir(), Demo: true}
		o.AddonsStore = &addons.Store{}
	})
	f.enrol("alice", flowPW)
	s := f.mustSignIn("alice")
	f.stepUp(s)
	sub := f.ev.Subscribe(events.TopicAddon)
	defer sub.Close()

	w := f.as(s, "POST", "/api/v1/addons/jellyfin/action", map[string]any{"action": "stop"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("action: %d %s", w.Code, w.Body)
	}
	ev := waitEvent(t, sub, events.TopicAddon)
	data, ok := ev.Data.(map[string]any)
	if !ok || data["id"] != "jellyfin" || data["action"] != "stop" {
		t.Fatalf("addon event data = %#v", ev.Data)
	}
}

func TestShareChangesPublishDriftTopic(t *testing.T) {
	f := newFlow(t, "none", nil, func(o *Options) {
		o.Shares = &shares.Service{Store: &shares.Mem{}, Applier: &shares.MemoryApplier{},
			Roots: []string{"/mnt"}, Accounts: &shares.MemoryAccounts{}}
	})
	f.enrol("alice", flowPW)
	s := f.mustSignIn("alice")
	sub := f.ev.Subscribe(events.TopicDrift)
	defer sub.Close()

	body := map[string]any{"name": "data", "path": "/mnt/data", "protocol": "smb", "enabled": true, "browseable": true, "readOnly": true}
	if w := f.as(s, "POST", "/api/v1/shares", body); w.Code != http.StatusCreated {
		t.Fatalf("create share: %d %s", w.Code, w.Body)
	}
	ev := waitEvent(t, sub, events.TopicDrift)
	data, ok := ev.Data.(map[string]any)
	if !ok || data["drift"] == nil {
		t.Fatalf("drift event data = %#v", ev.Data)
	}

	if w := f.as(s, "POST", "/api/v1/shares/apply", nil); w.Code != http.StatusOK {
		t.Fatalf("apply shares: %d %s", w.Code, w.Body)
	}
	waitEvent(t, sub, events.TopicDrift)
}
