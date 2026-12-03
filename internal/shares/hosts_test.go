package shares

import (
	"strings"
	"testing"
)

// exports(5): "IPv6 addresses must not be inside square brackets in /etc/exports lest they be confused with
// character-class wildcard matches." Brackets are the exportfs/mount.nfs command-line form, so the API accepts them
// and stores the bare address the renderer needs.
func TestIPv6HostsAreNormalized(t *testing.T) {
	roots := []string{"/mnt/tank"}
	s := share("ipv6", "nfs", "/mnt/tank/media")
	s.HostsAllow = []string{"[2001:db8::50]", " [2001:db8::/64] ", "192.168.1.0/24"}
	if err := Validate(&s, roots); err != nil {
		t.Fatalf("bracketed IPv6 refused: %v", err)
	}
	if s.HostsAllow[0] != "2001:db8::50" || s.HostsAllow[1] != "2001:db8::/64" {
		t.Fatalf("hosts not normalized: %v", s.HostsAllow)
	}
	out := RenderExports([]Share{s})
	if strings.Contains(out, "[") || strings.Contains(out, "]") {
		t.Fatalf("brackets reached /etc/exports (a character class there):\n%s", out)
	}
	for _, want := range []string{
		"2001:db8::50(ro,sync,no_subtree_check,root_squash)",
		"2001:db8::/64(ro,sync,no_subtree_check,root_squash)",
		"192.168.1.0/24(ro,sync,no_subtree_check,root_squash)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestHostsAllowStillRejectsJunk(t *testing.T) {
	roots := []string{"/mnt/tank"}
	for _, h := range []string{"", "[", "]", "[fe80::1", "media.lan", "*", "192.168.1.0/33", "2001:db8::/129"} {
		s := share("x", "smb", "/mnt/tank/a")
		s.HostsAllow = []string{h}
		if err := Validate(&s, roots); err == nil {
			t.Errorf("host %q accepted", h)
		}
	}
}
