package privd

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/serpis172/Yubeos/internal/priv"
)

// The helper is the privilege boundary: a compromised daemon must not be able to turn "install this share file"
// into code execution as root (smb.conf has root preexec / magic script / include, exports has no_root_squash).
// So besides Samba's own parser, the helper accepts only the exact shapes shares.RenderSamba / RenderExports
// produce. Anything else is refused, however well formed.

var (
	smbSectionRE = regexp.MustCompile(`^\[[A-Za-z0-9][A-Za-z0-9._-]{0,31}\]$`)
	smbUserRE    = regexp.MustCompile(`^[@A-Za-z0-9._, -]+$`)
	smbHostRE    = regexp.MustCompile(`^[0-9A-Fa-f.:/ ]+$`)
	nfsClientRE  = regexp.MustCompile(`^([0-9A-Fa-f.:/*]+)\(([a-z_,]+)\)$`)

	smbKeys = map[string]bool{
		"path": true, "comment": true, "read only": true, "guest ok": true, "browseable": true,
		"valid users": true, "valid groups": true, "hosts allow": true, "vfs objects": true,
		"recycle:repository": true, "recycle:keeptree": true, "recycle:versions": true, "fruit:time machine": true,
	}
	smbVFS      = map[string]bool{"recycle": true, "fruit": true, "streams_xattr": true}
	smbReserved = map[string]bool{"global": true, "homes": true, "printers": true}
	nfsOptions  = map[string]bool{"ro": true, "rw": true, "sync": true, "no_subtree_check": true, "root_squash": true}
)

func hasControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

func badShareFile(format string, a ...any) *priv.Error {
	return priv.Errorf(priv.CodeInvalidParams, "refusing configuration: "+format, a...)
}

// checkSambaContent allows only share sections made of the parameters Yubeos renders.
func checkSambaContent(content string) *priv.Error {
	inShare := false
	for n, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			if strings.HasSuffix(line, `\`) {
				return badShareFile("line %d: line continuation", n+1)
			}
			continue
		}
		if strings.HasSuffix(line, `\`) || hasControl(line) {
			return badShareFile("line %d: line continuation or control character", n+1)
		}
		if smbSectionRE.MatchString(line) {
			if smbReserved[strings.ToLower(line[1:len(line)-1])] {
				return badShareFile("line %d: reserved section name", n+1)
			}
			inShare = true
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		key, val = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(val)
		if !ok || !inShare || !smbKeys[key] {
			return badShareFile("line %d: parameter %q is not allowed", n+1, key)
		}
		if err := checkSambaValue(key, val); err != nil {
			return badShareFile("line %d: %v", n+1, err)
		}
	}
	return nil
}

func checkSambaValue(key, val string) error {
	switch key {
	case "path":
		if !strings.HasPrefix(val, "/") || strings.ContainsAny(val, "%\"") {
			return fmt.Errorf("invalid path")
		}
	case "read only", "guest ok", "browseable", "recycle:keeptree", "recycle:versions", "fruit:time machine":
		if val != "yes" && val != "no" {
			return fmt.Errorf("%s must be yes or no", key)
		}
	case "recycle:repository":
		if val != ".recycle" {
			return fmt.Errorf("unexpected recycle repository")
		}
	case "valid users", "valid groups":
		if !smbUserRE.MatchString(val) {
			return fmt.Errorf("invalid %s", key)
		}
	case "hosts allow":
		if !smbHostRE.MatchString(val) {
			return fmt.Errorf("invalid hosts allow")
		}
	case "vfs objects":
		for _, m := range strings.Fields(val) {
			if !smbVFS[m] {
				return fmt.Errorf("vfs module %q is not allowed", m)
			}
		}
	}
	return nil
}

// checkExportsContent allows only "path client(opts)... # name" lines with the options Yubeos renders.
func checkExportsContent(content string) *priv.Error {
	for n, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if hasControl(line) {
			return badShareFile("line %d: control character", n+1)
		}
		if i := strings.Index(line, " # "); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return badShareFile("line %d: expected a path and at least one client", n+1)
		}
		path := strings.ReplaceAll(fields[0], `\040`, " ")
		if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, `\()`) {
			return badShareFile("line %d: invalid path", n+1)
		}
		for _, seg := range strings.Split(path, "/") {
			if seg == ".." {
				return badShareFile("line %d: path contains ..", n+1)
			}
		}
		for _, c := range fields[1:] {
			m := nfsClientRE.FindStringSubmatch(c)
			if m == nil {
				return badShareFile("line %d: client %q must be host(options)", n+1, c)
			}
			for _, o := range strings.Split(m[2], ",") {
				if !nfsOptions[o] {
					return badShareFile("line %d: export option %q is not allowed", n+1, o)
				}
			}
		}
	}
	return nil
}
