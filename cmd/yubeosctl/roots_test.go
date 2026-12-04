package main

import (
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/config"
)

// doctor names every group in files.roots that /etc/group does not have: a typo there hides the root from everyone,
// the admin included, and nothing else would explain it.
func TestRootsWithMissingGroups(t *testing.T) {
	exists := map[string]bool{"media": true, "users": true}
	f := config.Files{Roots: []config.Root{
		{Path: "/mnt/open"},
		{Path: "/mnt/media", Groups: []string{"media", "famliy", "famliy"}},
		{Path: "/mnt/photos", Groups: []string{"users", "nope"}},
	}}
	got := rootsWithMissingGroups(f, func(g string) bool { return exists[g] })
	want := []rootGroupProblem{{Path: "/mnt/media", Groups: []string{"famliy"}}, {Path: "/mnt/photos", Groups: []string{"nope"}}}
	if len(got) != len(want) {
		t.Fatalf("rootsWithMissingGroups = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Path != want[i].Path || strings.Join(got[i].Groups, ",") != strings.Join(want[i].Groups, ",") {
			t.Fatalf("rootsWithMissingGroups[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := rootsWithMissingGroups(f, func(string) bool { return true }); len(got) != 0 {
		t.Fatalf("known groups reported as missing: %+v", got)
	}
}

// doctor names every root that every signed-in user can reach (ROADMAP Item 7 stage 1).
func TestRootsWithoutGroups(t *testing.T) {
	f := config.Files{Roots: []config.Root{{Path: "/mnt/open"}, {Path: "/mnt/closed", Groups: []string{"media"}}}}
	got := rootsWithoutGroups(f)
	if len(got) != 1 || got[0] != "/mnt/open" {
		t.Fatalf("rootsWithoutGroups = %v", got)
	}
}
