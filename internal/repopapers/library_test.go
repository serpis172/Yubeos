package repopapers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func libraryService() *Service {
	tick := int64(0)
	return &Service{Store: NewMem(), Now: func() time.Time {
		tick++
		return time.Unix(1767225600+tick, 0)
	}}
}

func TestLibraryFiltersSortsAndIsolates(t *testing.T) {
	ctx := context.Background()
	svc := libraryService()
	a, err := svc.AddLibraryItem(ctx, "alice", LibraryItem{Title: "ZFS internals", URL: "https://example.org/zfs", Tags: []string{"storage", "zfs"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.AddLibraryItem(ctx, "alice", LibraryItem{Title: "Attention is all you need", URL: "https://arxiv.org/abs/1706.03762", Note: "transformer", Kind: "paper", Tags: []string{"ml"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddLibraryItem(ctx, "bob", LibraryItem{Title: "Bob's link", URL: "https://example.net/x"}); err != nil {
		t.Fatal(err)
	}

	items, err := svc.Library(ctx, "alice", "", "", "")
	if err != nil || len(items) != 2 {
		t.Fatalf("library = %+v, %v", items, err)
	}
	if items[0].ID != b.ID { // newest first
		t.Fatalf("recent order = %+v", items)
	}
	if tagged, _ := svc.Library(ctx, "alice", "", "ZFS", ""); len(tagged) != 1 || tagged[0].ID != a.ID {
		t.Fatalf("tag filter = %+v", tagged)
	}
	if found, _ := svc.Library(ctx, "alice", "transformer", "", ""); len(found) != 1 || found[0].ID != b.ID {
		t.Fatalf("text filter = %+v", found)
	}
	if byTitle, _ := svc.Library(ctx, "alice", "", "", "title"); len(byTitle) != 2 || byTitle[0].ID != b.ID {
		t.Fatalf("title order = %+v", byTitle)
	}
	// Another account cannot see or change the items.
	if other, _ := svc.Library(ctx, "bob", "zfs", "", ""); len(other) != 0 {
		t.Fatalf("library leaked between users: %+v", other)
	}
	if _, err := svc.UpdateLibraryItem(ctx, "bob", a); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob updated alice's item: %v", err)
	}
	if err := svc.DeleteLibraryItem(ctx, "bob", a.ID); errors.Is(err, ErrInvalid) {
		t.Fatalf("unexpected error shape: %v", err)
	}
	// And the owner can update and delete.
	a.Title = "OpenZFS internals"
	if _, err := svc.UpdateLibraryItem(ctx, "alice", a); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteLibraryItem(ctx, "alice", a.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := svc.Library(ctx, "alice", "", "", ""); len(left) != 1 {
		t.Fatalf("after delete = %+v", left)
	}
}

func TestLibraryValidation(t *testing.T) {
	ctx := context.Background()
	svc := libraryService()
	for _, it := range []LibraryItem{
		{Title: "", URL: "https://example.org"},
		{Title: "x", URL: "javascript:alert(1)"},
		{Title: "x", URL: "/relative"},
		{Title: "x", URL: "https://example.org", Kind: "movie"},
		{Title: "x", URL: "https://example.org", Tags: []string{"two words"}},
		{Title: "x", URL: "https://example.org", Note: string(make([]byte, 2001))},
	} {
		if _, err := svc.AddLibraryItem(ctx, "alice", it); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v: %v", it, err)
		}
	}
}
