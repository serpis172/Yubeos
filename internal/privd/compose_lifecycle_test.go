package privd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func TestResolveAddonDirRefusesEscapes(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "jellyfin"), 0o755); err != nil {
		t.Fatal(err)
	}
	ok, pe := resolveAddonDir(base, "jellyfin", filepath.Join(base, "jellyfin"))
	if pe != nil || ok != filepath.Join(base, "jellyfin") {
		t.Fatalf("valid dir: %q %v", ok, pe)
	}
	if _, pe := resolveAddonDir(base, "jellyfin", filepath.Join(base, "..", "outside")); pe == nil || pe.Code != priv.CodeForbidden {
		t.Fatalf("parent escape accepted: %v", pe)
	}
	// A sibling that does not exist is refused as missing, never resolved.
	if _, pe := resolveAddonDir(base, "other", filepath.Join(base, "other")); pe == nil || pe.Code != priv.CodeNotFound {
		t.Fatalf("missing sibling: %v", pe)
	}
	if _, pe := resolveAddonDir(base, "jellyfin", base); pe == nil {
		t.Fatal("the base directory itself was accepted")
	}
	// A directory inside the tree that is a symlink to somewhere else must be refused after resolution.
	if err := os.Symlink(t.TempDir(), filepath.Join(base, "evil")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, pe := resolveAddonDir(base, "evil", filepath.Join(base, "evil")); pe == nil || pe.Code != priv.CodeForbidden {
		t.Fatalf("symlink escape accepted: %v", pe)
	}
	// A symlink that stays inside the tree is still not the add-on's own directory: the base name must match.
	if err := os.Symlink(filepath.Join(base, "jellyfin"), filepath.Join(base, "alias")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, pe := resolveAddonDir(base, "alias", filepath.Join(base, "alias")); pe == nil {
		t.Fatal("a symlink alias was accepted as the package directory")
	}
	if _, pe := resolveAddonDir(base, "missing", filepath.Join(base, "missing")); pe == nil || pe.Code != priv.CodeNotFound {
		t.Fatalf("missing package: %v", pe)
	}
}
