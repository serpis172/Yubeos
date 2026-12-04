package privd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

const (
	maxConfSize = 256 << 10
	managedHead = "# Managed by Yubeos"
)

// Variables only so tests can point them at a temporary directory.
var (
	sambaConf  = "/etc/samba/yubeos.conf"
	nfsExports = "/etc/exports.d/yubeos.exports"
)

// RegisterShares adds the Phase 6 sharing methods. The daemon never writes /etc itself: it sends the rendered file
// here, where Samba's own parser validates it before the live configuration is replaced.
func RegisterShares(s *Server) {
	s.Register(Method{Name: "shares.smb", Class: Mutate, Handle: applySamba})
	s.Register(Method{Name: "shares.nfs", Class: Mutate, Handle: applyNFS})
	s.Register(Method{Name: "shares.status", Class: Read, Handle: sharesStatus})
	registerSambaUsers(s)
}

type sharesInput struct {
	Content string `json:"content"`
	// Roots are the configured file roots (files.roots). The helper re-checks every exported path against them
	// after resolving symlinks; it never installs a configuration whose paths it has not verified itself.
	Roots []string `json:"roots"`
}

func checkManaged(content string) *priv.Error {
	if len(content) > maxConfSize {
		return priv.Errorf(priv.CodeInvalidParams, "configuration too large")
	}
	if !strings.HasPrefix(content, managedHead) {
		return priv.Errorf(priv.CodeInvalidParams, "refusing to install a file Yubeos did not generate")
	}
	if strings.ContainsRune(content, 0) {
		return priv.Errorf(priv.CodeInvalidParams, "configuration contains a NUL byte")
	}
	return nil
}

// checkPaths verifies that every directory the configuration exports stays inside the configured file roots
// once symlinks are followed. The daemon checks the path lexically when a share is saved, but a symlink created
// inside a root (e.g. /srv/media/escape -> /etc) passes that check while exporting its target. Only the helper
// runs as root with read access to the real tree, so the containment test on the resolved path belongs here.
func checkPaths(protocol, content string, roots []string) *priv.Error {
	if len(roots) == 0 {
		return priv.Errorf(priv.CodeInvalidParams, "no file roots configured: refusing to export an unchecked path")
	}
	cleanRoots := make([]string, 0, len(roots))
	realRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		clean := filepath.Clean(r)
		if !filepath.IsAbs(clean) || clean == "/" || strings.Contains(r, "..") {
			return priv.Errorf(priv.CodeInvalidParams, "invalid file root %q", r)
		}
		real, err := realPath(clean)
		if err != nil {
			return priv.Errorf(priv.CodeInvalidParams, "cannot resolve file root %q: %v", r, err)
		}
		cleanRoots = append(cleanRoots, clean)
		realRoots = append(realRoots, real)
	}
	for _, p := range exportedPaths(protocol, content) {
		clean := filepath.Clean(p)
		if !filepath.IsAbs(clean) {
			return priv.Errorf(priv.CodeInvalidParams, "share path %q is not absolute", p)
		}
		if !pathWithin(clean, cleanRoots) {
			return priv.Errorf(priv.CodeInvalidParams, "share path %q is outside the configured file roots", p)
		}
		real, err := realPath(clean)
		if err != nil {
			return priv.Errorf(priv.CodeInvalidParams, "cannot resolve share path %q: %v", p, err)
		}
		if !pathWithin(real, realRoots) {
			return priv.Errorf(priv.CodeInvalidParams, "share path %q resolves to %q, outside the configured file roots", p, real)
		}
	}
	return nil
}

// exportedPaths extracts the directories a rendered configuration serves: "path = ..." values in smb.conf and
// the leading field of each exports(5) line, with the \040 space escape decoded.
func exportedPaths(protocol, content string) []string {
	out := []string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		if protocol == "nfs" {
			if f := strings.Fields(line); len(f) > 0 {
				out = append(out, strings.ReplaceAll(f[0], `\040`, " "))
			}
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), "path") {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

// pathWithin reports whether p is root itself or below it.
func pathWithin(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// realPath resolves symlinks in the longest existing prefix of p. A component that does not exist yet cannot be
// escaped through, so the missing suffix is appended to the resolved prefix unchanged.
func realPath(p string) (string, error) {
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("not an absolute path")
	}
	var suffix []string
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				real = filepath.Join(real, suffix[i])
			}
			return real, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		suffix = append(suffix, filepath.Base(p))
		p = parent
	}
}

func applySamba(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	var in sharesInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid request")
	}
	if pe := checkManaged(in.Content); pe != nil {
		return nil, pe
	}
	if pe := checkSambaContent(in.Content); pe != nil {
		return nil, pe
	}
	if pe := checkPaths("smb", in.Content, in.Roots); pe != nil {
		return nil, pe
	}
	if err := os.MkdirAll(filepath.Dir(sambaConf), 0o755); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "samba not installed: %v", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(sambaConf), ".yubeos-*.conf")
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot write configuration: %v", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(in.Content); err != nil {
		tmp.Close()
		return nil, priv.Errorf(priv.CodeInternal, "cannot write configuration: %v", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return nil, priv.Errorf(priv.CodeInternal, "%v", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "%v", err)
	}
	// testparm validates the generated file INCLUDING the shares it declares; a syntax error never reaches smbd.
	// (-s only suppresses the "press enter" prompt: testparm has no -q option and exits 1 on an unknown flag.)
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, "testparm", "-s", tmpName).CombinedOutput()
	if err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "testparm rejected the configuration: %s", strings.TrimSpace(string(out)))
	}
	// An unknown parameter is only a warning for testparm (exit status 0) and smbd would ignore it: a restriction
	// that is silently dropped is worse than a refused apply, so treat it as an error.
	if strings.Contains(string(out), "Unknown parameter") {
		return nil, priv.Errorf(priv.CodeInvalidParams, "testparm does not know a parameter in the configuration: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Rename(tmpName, sambaConf); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot install configuration: %v", err)
	}
	_ = exec.CommandContext(vctx, "smbcontrol", "all", "reload-config").Run()
	return map[string]string{"hash": hashFile(sambaConf)}, nil
}

func applyNFS(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	var in sharesInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid request")
	}
	if pe := checkManaged(in.Content); pe != nil {
		return nil, pe
	}
	if pe := checkExportsContent(in.Content); pe != nil {
		return nil, pe
	}
	if pe := checkPaths("nfs", in.Content, in.Roots); pe != nil {
		return nil, pe
	}
	if err := os.MkdirAll(filepath.Dir(nfsExports), 0o755); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "NFS not installed: %v", err)
	}
	prev, prevErr := os.ReadFile(nfsExports) // kept to roll back: exportfs is the only validator NFS has
	if err := writeAtomic(nfsExports, in.Content); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot install exports: %v", err)
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(rctx, "exportfs", "-ra").CombinedOutput(); err != nil {
		// Do not leave a rejected file behind: it would break the next exportfs / nfs-server reload as well.
		if prevErr == nil {
			_ = writeAtomic(nfsExports, string(prev))
		} else {
			_ = os.Remove(nfsExports)
		}
		bctx, bcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer bcancel()
		_ = exec.CommandContext(bctx, "exportfs", "-ra").Run()
		return nil, priv.Errorf(priv.CodeInvalidParams, "exportfs rejected the exports: %s", strings.TrimSpace(string(out)))
	}
	return map[string]string{"hash": hashFile(nfsExports)}, nil
}

// writeAtomic replaces path with content (mode 0644) through a temporary file in the same directory.
func writeAtomic(path, content string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".yubeos-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after a successful rename
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func sharesStatus(context.Context, priv.Meta, json.RawMessage) (any, error) {
	return map[string]string{"smb": hashFile(sambaConf), "nfs": hashFile(nfsExports)}, nil
}

func hashFile(path string) string {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
