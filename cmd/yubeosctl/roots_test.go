package main

import (
	"testing"

	"github.com/serpis172/Yubeos/internal/config"
)

// doctor names every root that every signed-in user can reach (ROADMAP Item 7 stage 1).
func TestRootsWithoutGroups(t *testing.T) {
	f := config.Files{Roots: []config.Root{{Path: "/mnt/open"}, {Path: "/mnt/closed", Groups: []string{"media"}}}}
	got := rootsWithoutGroups(f)
	if len(got) != 1 || got[0] != "/mnt/open" {
		t.Fatalf("rootsWithoutGroups = %v", got)
	}
}
