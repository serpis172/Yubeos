package storage

import (
	"testing"
	"time"
)

func TestPlanIDsAreFreshPerPut(t *testing.T) {
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	p := NewPlans()
	p.Now = func() time.Time { return clock }
	plan := Plan{PoolName: "tank", Command: []string{"zpool", "create", "-f", "tank", "sda"}, Hash: "inv-1"}

	a := p.Put(plan)
	b := p.Put(plan)
	if a.ID == b.ID {
		t.Fatalf("two identical plans share the id %q", a.ID)
	}
	if len(a.ID) != 16 {
		t.Fatalf("id %q is not 8 random bytes in hex", a.ID)
	}
	if !a.CreatedAt.Equal(clock) {
		t.Fatalf("createdAt = %v, want the clock value", a.CreatedAt)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got, err := p.Get(id, "inv-1"); err != nil || got.ID != id {
			t.Fatalf("Get(%q) = %+v, %v", id, got, err)
		}
	}
	// The second Put must not have replaced the first.
	if got, err := p.Get(a.ID, "inv-1"); err != nil || got.ID != a.ID {
		t.Fatalf("first plan lost: %+v, %v", got, err)
	}
	// A plan is still bound to the inventory it was computed from.
	if _, err := p.Get(a.ID, "inv-2"); err == nil {
		t.Fatal("plan accepted with a different inventory hash")
	}
}

func TestPlansExpire(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	p := NewPlans()
	p.Now = func() time.Time { return now }
	plan := p.Put(Plan{PoolName: "tank", Hash: "inv-1"})
	now = now.Add(6 * time.Minute)
	if _, err := p.Get(plan.ID, "inv-1"); err == nil {
		t.Fatal("a 6 minute old plan was accepted")
	}
}
