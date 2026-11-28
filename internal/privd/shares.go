package privd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

const (
	sambaConf   = "/etc/samba/yubeos.conf"
	nfsExports  = "/etc/exports.d/yubeos.exports"
	maxConfSize = 256 << 10
	managedHead = "# Managed by Yubeos"
)

// RegisterShares adds the Phase 6 sharing methods. The daemon never writes /etc itself: it sends the rendered file
// here, where Samba's own parser validates it before the live configuration is replaced.
func RegisterShares(s *Server) {
	s.Register(Method{Name: "shares.smb", Class: Mutate, Handle: applySamba})
	s.Register(Method{Name: "shares.nfs", Class: Mutate, Handle: applyNFS})
	s.Register(Method{Name: "shares.status", Class: Read, Handle: sharesStatus})
}

type sharesInput struct {
	Content string `json:"content"`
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

func applySamba(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	var in sharesInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid request")
	}
	if pe := checkManaged(in.Content); pe != nil {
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
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(vctx, "testparm", "-s", "-q", tmpName).CombinedOutput(); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "testparm rejected the configuration: %s", strings.TrimSpace(string(out)))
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
	dir := filepath.Dir(nfsExports)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "NFS not installed: %v", err)
	}
	tmp, err := os.CreateTemp(dir, ".yubeos-*.exports")
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot write exports: %v", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(in.Content); err != nil {
		tmp.Close()
		return nil, priv.Errorf(priv.CodeInternal, "cannot write exports: %v", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "%v", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "%v", err)
	}
	if err := os.Rename(tmpName, nfsExports); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot install exports: %v", err)
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(rctx, "exportfs", "-ra").CombinedOutput(); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "exportfs rejected the exports: %s", strings.TrimSpace(string(out)))
	}
	return map[string]string{"hash": hashFile(nfsExports)}, nil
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
