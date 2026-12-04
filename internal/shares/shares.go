// Package shares renders SMB (Samba) and NFS exports from the stored share list (docs/modules/storage.md §5,
// Phase 6). Rendering is pure and tested; applying writes the file through the privileged helper, which validates
// it with testparm before replacing the live configuration.
package shares

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Errors returned to the API layer.
var (
	ErrInvalid  = errors.New("shares: invalid")
	ErrExists   = errors.New("shares: name already used")
	ErrNotFound = errors.New("shares: not found")
)

// Share is one SMB or NFS export.
type Share struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Protocol    string    `json:"protocol"` // smb | nfs
	Path        string    `json:"path"`
	Comment     string    `json:"comment,omitempty"`
	ReadOnly    bool      `json:"readOnly"`
	GuestOK     bool      `json:"guestOk"`
	Browseable  bool      `json:"browseable"`
	TimeMachine bool      `json:"timeMachine"`
	RecycleBin  bool      `json:"recycleBin"`
	ValidUsers  []string  `json:"validUsers"`
	ValidGroups []string  `json:"validGroups"`
	HostsAllow  []string  `json:"hostsAllow"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

var (
	nameRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	identRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}$`)
)

// reservedNames are special section names in smb.conf: a share called "global" would silently rewrite the global
// settings, "homes" and "printers" are expanded by Samba itself. Share names are case-insensitive.
var reservedNames = map[string]bool{"global": true, "homes": true, "printers": true}

// badPathChar reports characters that would break out of a config line or be expanded by Samba/NFS:
// control characters, backslash, comment markers and the % of Samba variable substitution.
func badPathChar(r rune) bool {
	return r < 0x20 || r == 0x7f || r == '\\' || r == '#' || r == ';' || r == '%' || r == '"'
}

// Validate checks a share against the configured file roots.
func Validate(s *Share, roots []string) error {
	if !nameRE.MatchString(s.Name) {
		return fmt.Errorf("%w: name must be 1..32 characters of letters, digits, dot, underscore or dash", ErrInvalid)
	}
	if reservedNames[strings.ToLower(s.Name)] {
		return fmt.Errorf("%w: %q is reserved by Samba", ErrInvalid, s.Name)
	}
	if s.Protocol != "smb" && s.Protocol != "nfs" {
		return fmt.Errorf("%w: protocol must be smb or nfs", ErrInvalid)
	}
	if len(s.Comment) > 120 {
		return fmt.Errorf("%w: comment is too long", ErrInvalid)
	}
	clean := filepath.Clean(s.Path)
	if !filepath.IsAbs(clean) || clean == "/" || strings.ContainsRune(clean, 0) || strings.Contains(s.Path, "..") {
		return fmt.Errorf("%w: path must be an absolute directory inside a configured root", ErrInvalid)
	}
	if strings.IndexFunc(clean, badPathChar) >= 0 {
		return fmt.Errorf("%w: path contains a character that is not allowed in a share path", ErrInvalid)
	}
	if !withinRoots(clean, roots) {
		return fmt.Errorf("%w: path is outside the configured file roots", ErrInvalid)
	}
	s.Path = clean
	if s.GuestOK && len(s.ValidUsers) == 0 && len(s.ValidGroups) == 0 && s.Protocol == "smb" {
		return fmt.Errorf("%w: a guest share must not be open to everyone implicitly; set guestOk off", ErrInvalid)
	}
	for _, id := range append(append([]string{}, s.ValidUsers...), s.ValidGroups...) {
		if !identRE.MatchString(id) {
			return fmt.Errorf("%w: invalid user or group %q", ErrInvalid, id)
		}
	}
	if len(s.ValidUsers) > 64 || len(s.ValidGroups) > 64 || len(s.HostsAllow) > 32 {
		return fmt.Errorf("%w: too many users, groups or hosts", ErrInvalid)
	}
	for i, h := range s.HostsAllow {
		// Brackets are how exportfs and mount.nfs write an IPv6 address on the command line, so people paste them
		// here. exports(5) forbids them in /etc/exports ("[...]" is a character class there), so the brackets are
		// stripped once, on input, and the stored value is what gets rendered.
		h = strings.TrimSpace(h)
		if len(h) > 1 && h[0] == '[' && h[len(h)-1] == ']' {
			h = h[1 : len(h)-1]
		}
		if net.ParseIP(h) == nil {
			if _, _, err := net.ParseCIDR(h); err != nil {
				return fmt.Errorf("%w: %q is not an IP or CIDR", ErrInvalid, s.HostsAllow[i])
			}
		}
		s.HostsAllow[i] = h
	}
	if s.Protocol == "nfs" && len(s.HostsAllow) == 0 {
		// NFS trusts the uid the client claims, so "any host" is never a sensible default: name the clients.
		return fmt.Errorf("%w: an NFS share needs at least one client (an IP address or a CIDR network such as 192.168.1.0/24)", ErrInvalid)
	}
	if s.Protocol == "nfs" && s.TimeMachine {
		return fmt.Errorf("%w: time machine is SMB-only", ErrInvalid)
	}
	if s.Protocol == "nfs" && (s.GuestOK || s.RecycleBin) {
		return fmt.Errorf("%w: guestOk and recycleBin are SMB-only", ErrInvalid)
	}
	return nil
}

func withinRoots(p string, roots []string) bool {
	for _, r := range roots {
		root := filepath.Clean(r)
		if p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// RenderSamba returns the content of /etc/samba/yubeos.conf.
func RenderSamba(list []Share) string {
	active := make([]Share, 0, len(list))
	for _, s := range list {
		if s.Enabled && s.Protocol == "smb" {
			active = append(active, s)
		}
	}
	sort.Slice(active, func(i, j int) bool { return strings.ToLower(active[i].Name) < strings.ToLower(active[j].Name) })
	var b strings.Builder
	b.WriteString("# Managed by Yubeos — do not edit by hand.\n")
	b.WriteString("# Included from smb.conf; external edits are reported as drift and can be re-applied from the UI.\n\n")
	for _, s := range active {
		fmt.Fprintf(&b, "[%s]\n", s.Name)
		fmt.Fprintf(&b, "   path = %s\n", s.Path)
		if s.Comment != "" {
			fmt.Fprintf(&b, "   comment = %s\n", sanitize(s.Comment))
		}
		fmt.Fprintf(&b, "   read only = %s\n", yesNo(s.ReadOnly))
		fmt.Fprintf(&b, "   guest ok = %s\n", yesNo(s.GuestOK))
		fmt.Fprintf(&b, "   browseable = %s\n", yesNo(s.Browseable))
		// Samba has no "valid groups": a group is written @name inside "valid users" (an unknown parameter is only a
		// warning and is ignored, which would leave the share open to every authenticated user).
		if len(s.ValidUsers) > 0 || len(s.ValidGroups) > 0 {
			who := append([]string{}, s.ValidUsers...)
			for _, g := range s.ValidGroups {
				who = append(who, "@"+g)
			}
			fmt.Fprintf(&b, "   valid users = %s\n", strings.Join(who, ", "))
		}
		if len(s.HostsAllow) > 0 {
			fmt.Fprintf(&b, "   hosts allow = %s\n", strings.Join(s.HostsAllow, " "))
		}
		// One "vfs objects" line only: a second one would override the first. fruit must precede streams_xattr.
		var vfs []string
		if s.RecycleBin {
			vfs = append(vfs, "recycle")
		}
		if s.TimeMachine {
			vfs = append(vfs, "fruit", "streams_xattr")
		}
		if len(vfs) > 0 {
			fmt.Fprintf(&b, "   vfs objects = %s\n", strings.Join(vfs, " "))
		}
		if s.RecycleBin {
			b.WriteString("   recycle:repository = .recycle\n   recycle:keeptree = yes\n   recycle:versions = yes\n")
		}
		if s.TimeMachine {
			b.WriteString("   fruit:time machine = yes\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// RenderExports returns the content of /etc/exports.d/yubeos.exports.
func RenderExports(list []Share) string {
	active := make([]Share, 0, len(list))
	for _, s := range list {
		if s.Enabled && s.Protocol == "nfs" {
			active = append(active, s)
		}
	}
	sort.Slice(active, func(i, j int) bool { return strings.ToLower(active[i].Name) < strings.ToLower(active[j].Name) })
	var b strings.Builder
	b.WriteString("# Managed by Yubeos — do not edit by hand.\n")
	for _, s := range active {
		hosts := s.HostsAllow
		if len(hosts) == 0 {
			// Shares saved before clients became mandatory: exporting them to "*" would publish the directory to
			// every host on the network, so they stay unexported until the admin names the clients.
			fmt.Fprintf(&b, "# not exported: %s has no clients (edit the share and list the allowed IPs or networks)\n", s.Name)
			continue
		}
		opts := []string{"sync", "no_subtree_check", "root_squash"}
		if s.ReadOnly {
			opts = append([]string{"ro"}, opts...)
		} else {
			opts = append([]string{"rw"}, opts...)
		}
		// exports(5): options apply only to the client name they are attached to, so every client needs its own
		// "(options)" — "a b(ro)" would leave "a" with the defaults (read-write).
		group := "(" + strings.Join(opts, ",") + ")"
		clients := make([]string, len(hosts))
		for i, h := range hosts {
			clients[i] = h + group
		}
		// A space inside the path is written as \040 (white space separates the fields).
		fmt.Fprintf(&b, "%s %s # %s\n", strings.ReplaceAll(s.Path, " ", `\040`), strings.Join(clients, " "), s.Name)
	}
	return b.String()
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// sanitize strips characters that could break out of a Samba value.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == '\n' || r == '\r' || r == '#' || r == ';' {
			return ' '
		}
		return r
	}, s)
}

// Hash fingerprints a rendered configuration for drift detection.
func Hash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// DriftState is the comparison between the rendered and the installed configuration.
type DriftState struct {
	Protocol  string `json:"protocol"`
	State     string `json:"state"` // in-sync | drift | not-applied | unavailable
	Installed string `json:"installedHash,omitempty"`
	Desired   string `json:"desiredHash"`
	Detail    string `json:"detail,omitempty"`
}

// Applier installs a rendered configuration and reports the hash of the installed one. The production
// implementation goes through yubeos-priv (testparm validation before replacement).
type Applier interface {
	Apply(ctx context.Context, protocol, content string) error
	Current(ctx context.Context, protocol string) (hash string, err error)
}

// Status computes drift for both protocols.
func Status(ctx context.Context, a Applier, list []Share) []DriftState {
	out := []DriftState{}
	for _, p := range []struct {
		name    string
		content string
	}{{"smb", RenderSamba(list)}, {"nfs", RenderExports(list)}} {
		st := DriftState{Protocol: p.name, Desired: Hash(p.content)}
		if a == nil {
			st.State = "unavailable"
			out = append(out, st)
			continue
		}
		cur, err := a.Current(ctx, p.name)
		switch {
		case err != nil:
			st.State = "unavailable"
			st.Detail = err.Error()
		case cur == "":
			st.State = "not-applied"
		default:
			st.Installed = cur
			if st.Installed == st.Desired {
				st.State = "in-sync"
			} else {
				st.State = "drift"
			}
		}
		out = append(out, st)
	}
	return out
}

// ApplyAll renders and installs both configurations.
func ApplyAll(ctx context.Context, a Applier, list []Share) error {
	if a == nil {
		return errors.New("shares: no applier configured")
	}
	if err := a.Apply(ctx, "smb", RenderSamba(list)); err != nil {
		return fmt.Errorf("samba: %w", err)
	}
	if err := a.Apply(ctx, "nfs", RenderExports(list)); err != nil {
		return fmt.Errorf("nfs: %w", err)
	}
	return nil
}
