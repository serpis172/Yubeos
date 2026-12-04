package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/shares"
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

func richShares() []shares.Share {
	return []shares.Share{
		{ID: "a", Name: "media", Protocol: "smb", Path: "/mnt/tank/My Media", Comment: "family; stuff # x", Browseable: true, Enabled: true,
			ValidUsers: []string{"alice", "bob"}, ValidGroups: []string{"staff"}, HostsAllow: []string{"192.168.1.0/24", "fe80::1"},
			RecycleBin: true, TimeMachine: true},
		{ID: "b", Name: "open", Protocol: "smb", Path: "/mnt/tank/open", GuestOK: true, ReadOnly: true, Enabled: true},
		{ID: "c", Name: "nfs1", Protocol: "nfs", Path: "/mnt/tank/My Media", HostsAllow: []string{"10.0.0.0/8", "10.1.1.1"}, Enabled: true},
		{ID: "d", Name: "nfs2", Protocol: "nfs", Path: "/mnt/tank/ro", ReadOnly: true, Enabled: true},
	}
}

func TestHelperAcceptsWhatTheRendererEmits(t *testing.T) {
	if pe := checkSambaContent(shares.RenderSamba(richShares())); pe != nil {
		t.Fatalf("samba: %v", pe)
	}
	if pe := checkExportsContent(shares.RenderExports(richShares())); pe != nil {
		t.Fatalf("exports: %v", pe)
	}
	if pe := checkSambaContent(shares.RenderSamba(nil)); pe != nil {
		t.Fatalf("empty samba: %v", pe)
	}
}

func TestHelperRefusesDangerousSambaContent(t *testing.T) {
	head := "# Managed by Yubeos\n"
	for name, body := range map[string]string{
		"root preexec":      "[x]\n   path = /mnt/a\n   root preexec = /bin/sh -c id\n",
		"magic script":      "[x]\n   path = /mnt/a\n   magic script = evil.sh\n",
		"include":           "include = /etc/shadow\n",
		"global section":    "[global]\n   path = /mnt/a\n",
		"HOMES":             "[HOMES]\n   path = /mnt/a\n",
		"param before sect": "path = /mnt/a\n[x]\n",
		"continuation":      "[x]\n   path = /mnt/a\\\n   guest ok = yes\n",
		"bad vfs":           "[x]\n   path = /mnt/a\n   vfs objects = shadow_copy2 recycle\n",
		"path var":          "[x]\n   path = /mnt/%U\n",
		"relative path":     "[x]\n   path = mnt/a\n",
		"bool junk":         "[x]\n   path = /mnt/a\n   guest ok = maybe\n",
		"nul-ish control":   "[x]\n   path = /mnt/a\x01\n",
	} {
		if pe := checkSambaContent(head + body); pe == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestHelperRefusesDangerousExports(t *testing.T) {
	head := "# Managed by Yubeos\n"
	for name, body := range map[string]string{
		"no_root_squash": "/mnt/a 10.0.0.1(rw,no_root_squash)\n",
		"insecure":       "/mnt/a *(rw,insecure)\n",
		"no options":     "/mnt/a *\n",
		"options split":  "/mnt/a 10.0.0.1 10.0.0.2(ro)\n",
		"relative":       "mnt/a *(ro)\n",
		"dotdot":         "/mnt/../etc *(ro)\n",
		"only path":      "/mnt/a\n",
		"backslash":      "/mnt/a\\x *(ro)\n",
	} {
		if pe := checkExportsContent(head + body); pe == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// a harmless first line must not hide a dangerous second one
	if pe := checkExportsContent(head + "/mnt/a *(ro)\n/ *(rw,no_root_squash)\n"); pe == nil {
		t.Error("second export line with no_root_squash accepted")
	}
}

// fakeExportfs puts an "exportfs" in PATH that fails whenever the exports file contains the word BAD.
func fakeExportfs(t *testing.T, file string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nif grep -q BAD '" + file + "' 2>/dev/null; then echo 'exportfs: bad line' >&2; exit 1; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "exportfs"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// nfsRoot builds a file root with two exported directories, so the handler's own path check passes too.
func nfsRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func callNFS(t *testing.T, root, content string) error {
	t.Helper()
	raw, _ := json.Marshal(sharesInput{Content: content, Roots: []string{root}})
	_, err := applyNFS(context.Background(), priv.Meta{}, raw)
	return err
}

func TestNFSRejectedByExportfsIsRolledBack(t *testing.T) {
	old := nfsExports
	nfsExports = filepath.Join(t.TempDir(), "exports.d", "yubeos.exports")
	t.Cleanup(func() { nfsExports = old })
	fakeExportfs(t, nfsExports)
	root := nfsRoot(t)

	good := managedHead + "\n" + filepath.Join(root, "a") + " 10.0.0.1(ro,sync) # a\n"
	if err := callNFS(t, root, good); err != nil {
		t.Fatal(err)
	}
	// exportfs rejects this one (the fake looks for "BAD" in the comment, which the validator allows)
	bad := managedHead + "\n" + filepath.Join(root, "b") + " 10.0.0.1(rw,sync) # BAD\n"
	if err := callNFS(t, root, bad); err == nil || !strings.Contains(err.Error(), "exportfs rejected") {
		t.Fatalf("want exportfs rejection, got %v", err)
	}
	if b, _ := os.ReadFile(nfsExports); string(b) != good {
		t.Fatalf("previous exports not restored, file now:\n%s", b)
	}
	// first-ever install that fails leaves nothing behind
	if err := os.Remove(nfsExports); err != nil {
		t.Fatal(err)
	}
	if err := callNFS(t, root, bad); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := os.Stat(nfsExports); !os.IsNotExist(err) {
		t.Fatalf("rejected file left behind: %v", err)
	}
}

// The apply path with the real parser: what the renderer emits must be accepted and installed byte for byte.
func TestApplySambaWithRealTestparm(t *testing.T) {
	if _, err := exec.LookPath("testparm"); err != nil {
		t.Skip("testparm (Samba) not installed")
	}
	old := sambaConf
	sambaConf = filepath.Join(t.TempDir(), "samba", "yubeos.conf")
	t.Cleanup(func() { sambaConf = old })

	call := func(content string) error {
		raw, _ := json.Marshal(sharesInput{Content: content, Roots: []string{"/mnt"}})
		_, err := applySamba(context.Background(), priv.Meta{}, raw)
		return err
	}
	good := shares.RenderSamba(richShares())
	if err := call(good); err != nil {
		t.Fatalf("what the renderer emits was refused: %v", err)
	}
	if b, _ := os.ReadFile(sambaConf); string(b) != good {
		t.Fatalf("installed file differs:\n%s", b)
	}
	// Both are refused before touching the live file: the allowlist stops the first, testparm itself the second.
	for name, bad := range map[string]string{
		"allowlist": "# Managed by Yubeos\n[x]\n   path = /tmp\n   root preexec = /bin/true\n",
		"syntax":    "# Managed by Yubeos\n[x\n   path = /tmp\n",
	} {
		if err := call(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if b, _ := os.ReadFile(sambaConf); string(b) != good {
		t.Fatalf("a refused apply changed the live file:\n%s", b)
	}
}

// If the allowlist ever lets a typo through, testparm's "Unknown parameter" warning must still stop the apply.
func TestApplySambaRefusesUnknownParameterWarning(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'Unknown parameter encountered: \"valid groups\"' >&2\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "testparm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := sambaConf
	sambaConf = filepath.Join(t.TempDir(), "yubeos.conf")
	t.Cleanup(func() { sambaConf = old })
	raw, _ := json.Marshal(sharesInput{Content: shares.RenderSamba(richShares()), Roots: []string{"/mnt"}})
	if _, err := applySamba(context.Background(), priv.Meta{}, raw); err == nil || !strings.Contains(err.Error(), "does not know a parameter") {
		t.Fatalf("warning not treated as an error: %v", err)
	}
	if _, err := os.Stat(sambaConf); !os.IsNotExist(err) {
		t.Fatal("file installed despite the warning")
	}
}
