package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setup builds three roots — one per Linux group, one public — plus a group lookup for two accounts.
func setupVisibility(t *testing.T) (svc *Service, aliceDir, bobDir, publicDir string) {
	t.Helper()
	base := t.TempDir()
	aliceDir, bobDir, publicDir = filepath.Join(base, "alice"), filepath.Join(base, "bob"), filepath.Join(base, "public")
	for _, d := range []string{aliceDir, bobDir, publicDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(aliceDir, "secret.txt"), []byte("alice"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc = NewSpecs([]Spec{
		{Path: aliceDir, Label: "Alice", Groups: []string{"media"}},
		{Path: bobDir, Label: "Bob", Groups: []string{"backup"}},
		{Path: publicDir, Label: "Public"},
	}, false).WithGroupLookup(func(user string) ([]string, error) {
		switch user {
		case "alice":
			return []string{"alice", "media"}, nil
		case "bob":
			return []string{"bob", "backup"}, nil
		}
		return nil, errors.New("unknown account")
	})
	return svc, aliceDir, bobDir, publicDir
}

func rootIDs(roots []Root) string {
	ids := make([]string, 0, len(roots))
	for _, r := range roots {
		ids = append(ids, r.ID)
	}
	return strings.Join(ids, ",")
}

// Acceptance criterion 1 of files §5, application side: an account sees only the roots its Linux groups allow, plus
// the roots that are visible to everyone.
func TestRootsAreFilteredPerPrincipal(t *testing.T) {
	svc, _, _, _ := setupVisibility(t)
	cases := map[string]string{
		"alice": "r1,r3", // media + public, not backup
		"bob":   "r2,r3",
		"":      "",   // no principal at all: no Linux groups, so nothing is visible
		"carol": "r3", // an account the lookup does not know
	}
	for user, want := range cases {
		if got := rootIDs(svc.Roots(Access{User: user, LinuxUser: user})); got != want {
			t.Fatalf("%q sees %q, want %q", user, got, want)
		}
	}
}

// The administrator role sees every configured root, group typo or not, so the owner of the machine cannot lose access
// to their own data; mode: ro still refuses its writes.
func TestAdminSeesEveryRoot(t *testing.T) {
	svc, _, bobDir, _ := setupVisibility(t)
	admin := Access{User: "owner", Admin: true} // no Linux groups at all: the role alone grants visibility
	if got := rootIDs(svc.Roots(admin)); got != "r1,r2,r3" {
		t.Fatalf("admin sees %q, want r1,r2,r3", got)
	}
	if _, err := svc.Mkdir(context.Background(), admin, "r2", ".", "from-admin"); err != nil {
		t.Fatalf("admin mkdir in bob's root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bobDir, "from-admin")); err != nil {
		t.Fatalf("admin write did not land: %v", err)
	}
	if _, err := svc.List(context.Background(), admin, "r1", ".", 0, "", ""); err != nil {
		t.Fatalf("admin list alice's root: %v", err)
	}
	ro := NewSpecs([]Spec{{Path: bobDir, Label: "Archive", Groups: []string{"backup"}, ReadOnly: true}}, false)
	if _, err := ro.Mkdir(context.Background(), Access{User: "owner", Admin: true}, "r1", ".", "x"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("admin wrote to a read-only root: %v", err)
	}
}

// A hidden root must be indistinguishable from a missing one: no existence oracle, no listing, no write.
func TestHiddenRootAnswersLikeUnknownRoot(t *testing.T) {
	svc, _, bobDir, _ := setupVisibility(t)
	alice, bob := Access{User: "alice", LinuxUser: "alice"}, Access{User: "bob", LinuxUser: "bob"}
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"list", func() error { _, err := svc.List(context.Background(), alice, "r2", ".", 0, "", ""); return err }},
		{"stat", func() error { _, err := svc.Stat(context.Background(), alice, "r2", "secret.txt"); return err }},
		{"download", func() error { _, _, err := svc.OpenFile(context.Background(), alice, "r2", "secret.txt"); return err }},
		{"archive", func() error {
			var b strings.Builder
			return svc.Archive(context.Background(), alice, "r2", []string{"."}, &b)
		}},
		{"upload", func() error {
			_, err := svc.Upload(context.Background(), alice, "r2", ".", "x", strings.NewReader("x"), false)
			return err
		}},
		{"mkdir", func() error { _, err := svc.Mkdir(context.Background(), alice, "r2", ".", "x"); return err }},
		{"rename", func() error { _, err := svc.Rename(context.Background(), alice, "r2", "secret.txt", "y"); return err }},
		{"delete", func() error { return svc.Delete(context.Background(), alice, "r2", "secret.txt", false) }},
	} {
		if err := call.fn(); !errors.Is(err, ErrRootNotFound) {
			t.Fatalf("%s on a hidden root: %v, want ErrRootNotFound", call.name, err)
		}
	}
	// The owner still works, and nothing the other account attempted touched the disk.
	if err := os.WriteFile(filepath.Join(bobDir, "own.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := svc.List(context.Background(), bob, "r2", ".", 0, "", "")
	if err != nil || len(res.Entries) != 1 {
		t.Fatalf("owner listing = %+v, %v", res, err)
	}
}

// mode: ro is enforced server-side, not only by the UI.
func TestReadOnlyRootRefusesWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := NewSpecs([]Spec{{Path: dir, Label: "Archive", ReadOnly: true}}, false)
	me := Access{User: "alice", LinuxUser: "alice"}
	roots := svc.Roots(me)
	if len(roots) != 1 || !roots[0].ReadOnly {
		t.Fatalf("roots = %+v", roots)
	}
	if _, err := svc.Upload(context.Background(), me, "r1", ".", "new.txt", strings.NewReader("x"), false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("upload: %v", err)
	}
	if _, err := svc.Mkdir(context.Background(), me, "r1", ".", "dir"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := svc.Rename(context.Background(), me, "r1", "keep.txt", "gone.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("rename: %v", err)
	}
	if err := svc.Delete(context.Background(), me, "r1", "keep.txt", false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a write reached a read-only root")
	}
	f, _, err := svc.OpenFile(context.Background(), me, "r1", "keep.txt")
	if err != nil {
		t.Fatalf("reading a read-only root failed: %v", err)
	}
	f.Close()
}

// IDs are assigned before filtering, so a root keeps its ID when a caller's group membership changes.
func TestRootIDsAreStable(t *testing.T) {
	svc, _, _, _ := setupVisibility(t)
	if got := rootIDs(svc.Roots(Access{User: "bob", LinuxUser: "bob"})); got != "r2,r3" {
		t.Fatalf("ids = %q", got)
	}
	if got := rootIDs(svc.Roots(Access{User: "alice", LinuxUser: "alice"})); got != "r1,r3" {
		t.Fatalf("ids = %q", got)
	}
}
