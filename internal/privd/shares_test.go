package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

type shareHandler func(context.Context, priv.Meta, json.RawMessage) (any, error)

// setupRoots returns a root containing media/, plus an unrelated directory outside it.
func setupRoots(t *testing.T) (root, media, outside string) {
	t.Helper()
	root = t.TempDir()
	media = filepath.Join(root, "media")
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	outside = t.TempDir()
	return root, media, outside
}

func smbConfig(t *testing.T, path string) string {
	t.Helper()
	return managedHead + "\n\n[media]\n   path = " + path + "\n   read only = no\n"
}

func nfsConfig(path string) string {
	return managedHead + "\n" + path + " *(rw,sync,no_subtree_check,root_squash) # media\n"
}

func assertRejected(t *testing.T, h shareHandler, params any) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h(context.Background(), priv.Meta{}, raw)
	var pe *priv.Error
	if !errors.As(err, &pe) {
		t.Fatalf("want a priv.Error, got %v", err)
	}
	if pe.Code != priv.CodeInvalidParams {
		t.Fatalf("code = %q, want %q (%s)", pe.Code, priv.CodeInvalidParams, pe.Message)
	}
}

func TestCheckPathsAcceptsRootsAndMissingDirectories(t *testing.T) {
	root, media, _ := setupRoots(t)
	roots := []string{root}
	for _, p := range []string{root, media, filepath.Join(media, "not-created-yet")} {
		if pe := checkPaths("smb", smbConfig(t, p), roots); pe != nil {
			t.Fatalf("checkPaths(%q) rejected a path inside the root: %v", p, pe)
		}
	}
	// A space in an NFS path is written as \040 and must be decoded before the check.
	spacey := filepath.Join(media, "my share")
	if err := os.MkdirAll(spacey, 0o755); err != nil {
		t.Fatal(err)
	}
	if pe := checkPaths("nfs", nfsConfig(strings.ReplaceAll(spacey, " ", `\040`)), roots); pe != nil {
		t.Fatalf("checkPaths rejected a path with an escaped space: %v", pe)
	}
}

func TestCheckPathsRejectsSymlinkEscape(t *testing.T) {
	root, media, outside := setupRoots(t)
	if err := os.Symlink(outside, filepath.Join(media, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(media, "link")); err != nil {
		t.Fatal(err)
	}
	roots := []string{root}

	// The symlink itself is lexically inside the root but exports its target.
	if pe := checkPaths("smb", smbConfig(t, filepath.Join(media, "escape")), roots); pe == nil {
		t.Fatal("checkPaths accepted a symlink that leaves the root")
	}
	// A symlinked component in the middle of a path that does not exist yet is caught too.
	if pe := checkPaths("smb", smbConfig(t, filepath.Join(media, "link", "sub")), roots); pe == nil {
		t.Fatal("checkPaths accepted a path through a symlinked component")
	}
	if pe := checkPaths("nfs", nfsConfig(filepath.Join(media, "escape")), roots); pe == nil {
		t.Fatal("checkPaths accepted an NFS export reached through a symlink")
	}
}

func TestCheckPathsRejectsUnusableRoots(t *testing.T) {
	root, media, _ := setupRoots(t)
	cfg := smbConfig(t, media)
	for name, roots := range map[string][]string{
		"none":     nil,
		"root":     {"/"},
		"relative": {"relative"},
		"dotdot":   {root + "/../.."},
	} {
		if pe := checkPaths("smb", cfg, roots); pe == nil {
			t.Fatalf("%s: checkPaths accepted roots %v", name, roots)
		}
	}
	if pe := checkPaths("smb", smbConfig(t, "/etc"), []string{root}); pe == nil {
		t.Fatal("checkPaths accepted a path outside every root")
	}
	if pe := checkPaths("smb", smbConfig(t, "media"), []string{root}); pe == nil {
		t.Fatal("checkPaths accepted a relative path")
	}
}

func TestShareHandlersRejectSymlinkEscape(t *testing.T) {
	root, media, outside := setupRoots(t)
	if err := os.Symlink(outside, filepath.Join(media, "escape")); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(media, "escape")
	params := map[string]any{"content": smbConfig(t, bad), "roots": []string{root}}
	// The rejection happens before testparm/exportfs run, so no tool needs to be installed.
	assertRejected(t, applySamba, params)
	assertRejected(t, applyNFS, map[string]any{"content": nfsConfig(bad), "roots": []string{root}})
	assertRejected(t, applySamba, map[string]any{"content": smbConfig(t, media)})
	assertRejected(t, applyNFS, map[string]any{"content": nfsConfig(media)})
}
