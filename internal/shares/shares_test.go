package shares

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func share(name, proto, path string) Share {
	return Share{Name: name, Protocol: proto, Path: path, ReadOnly: true, Browseable: true, Enabled: true,
		RecycleBin: proto == "smb", ValidUsers: []string{}, ValidGroups: []string{}, HostsAllow: []string{}}
}

func TestValidate(t *testing.T) {
	roots := []string{"/mnt/tank", "/mnt/backup"}
	ok := share("media", "smb", "/mnt/tank/media")
	if err := Validate(&ok, roots); err != nil {
		t.Fatalf("valid share rejected: %v", err)
	}
	cases := map[string]Share{
		"name":      share("bad name", "smb", "/mnt/tank/media"),
		"protocol":  share("x", "ftp", "/mnt/tank/media"),
		"outside":   share("x", "smb", "/etc"),
		"root":      share("x", "smb", "/"),
		"traversal": share("x", "smb", "/mnt/tank/../etc"),
		"nfs guest": func() Share {
			s := share("x", "nfs", "/mnt/tank/a")
			s.HostsAllow = []string{"10.0.0.1"}
			s.GuestOK = true
			return s
		}(),
		"nfs tm": func() Share {
			s := share("x", "nfs", "/mnt/tank/a")
			s.HostsAllow = []string{"10.0.0.1"}
			s.TimeMachine = true
			return s
		}(),
		"bad host":  func() Share { s := share("x", "smb", "/mnt/tank/a"); s.HostsAllow = []string{"not-an-ip"}; return s }(),
		"bad user":  func() Share { s := share("x", "smb", "/mnt/tank/a"); s.ValidUsers = []string{"a/b"}; return s }(),
		"guest smb": func() Share { s := share("x", "smb", "/mnt/tank/a"); s.GuestOK = true; return s }(),
	}
	for name, s := range cases {
		s := s
		if err := Validate(&s, roots); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	withHosts := share("x", "smb", "/mnt/tank/a")
	withHosts.HostsAllow = []string{"192.168.1.0/24", "10.0.0.5"}
	if err := Validate(&withHosts, roots); err != nil {
		t.Fatalf("hosts rejected: %v", err)
	}
}

func TestRenderSamba(t *testing.T) {
	a := share("media", "smb", "/mnt/tank/media")
	a.Comment = "Media\n[evil]"
	a.ReadOnly = false
	a.ValidUsers = []string{"alice"}
	a.ValidGroups = []string{"yubeos-user"}
	a.HostsAllow = []string{"192.168.1.0/24"}
	b := share("backup", "smb", "/mnt/backup")
	b.Enabled = false
	out := RenderSamba([]Share{b, a})
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "[evil") {
			t.Fatalf("comment injection created a section:\n%s", out)
		}
	}
	if !strings.Contains(out, "comment = Media [evil]") {
		t.Fatalf("comment was not preserved on one line:\n%s", out)
	}
	if strings.Contains(out, "[backup]") {
		t.Fatal("disabled share rendered")
	}
	if strings.Contains(out, "valid groups") || strings.Count(out, "valid users") != 1 {
		t.Fatalf("groups must be folded into the single valid users line:\n%s", out)
	}
	for _, want := range []string{"[media]", "path = /mnt/tank/media", "read only = no", "valid users = alice, @yubeos-user", "hosts allow = 192.168.1.0/24", "vfs objects = recycle", "browseable = yes"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if !strings.HasPrefix(out, "# Managed by Yubeos") {
		t.Fatal("missing managed header")
	}
}

func TestRenderExports(t *testing.T) {
	a := share("media", "nfs", "/mnt/tank/media")
	a.HostsAllow = []string{"192.168.1.0/24"}
	b := share("scratch", "nfs", "/mnt/backup/scratch")
	b.ReadOnly = false
	out := RenderExports([]Share{a, b})
	if !strings.Contains(out, "/mnt/tank/media 192.168.1.0/24(ro,sync,no_subtree_check,root_squash)") {
		t.Fatalf("export line:\n%s", out)
	}
	// a share without clients (saved before they became mandatory) must never be published to "*"
	if strings.Contains(out, "/mnt/backup/scratch") || strings.Contains(out, "*(") {
		t.Fatalf("a share without clients was exported:\n%s", out)
	}
	if !strings.Contains(out, "# not exported: scratch has no clients") {
		t.Fatalf("the skipped share is not explained:\n%s", out)
	}
}

func TestNFSNeedsExplicitClients(t *testing.T) {
	roots := []string{"/mnt/tank"}
	s := share("data", "nfs", "/mnt/tank/data")
	if err := Validate(&s, roots); err == nil || !strings.Contains(err.Error(), "at least one client") {
		t.Fatalf("NFS without clients accepted: %v", err)
	}
	s.HostsAllow = []string{"*"}
	if err := Validate(&s, roots); err == nil {
		t.Fatal(`"*" accepted as a client`)
	}
	s.HostsAllow = []string{"192.168.1.0/24", "10.0.0.5"}
	if err := Validate(&s, roots); err != nil {
		t.Fatalf("valid clients refused: %v", err)
	}
	// SMB keeps hosts allow optional: an empty list means "every host Samba would accept"
	smb := share("docs", "smb", "/mnt/tank/docs")
	if err := Validate(&smb, roots); err != nil {
		t.Fatalf("SMB without hosts refused: %v", err)
	}
}

func TestStatusAndApply(t *testing.T) {
	ctx := context.Background()
	list := []Share{share("media", "smb", "/mnt/tank/media"), share("media-nfs", "nfs", "/mnt/tank/media")}
	ap := &MemoryApplier{}
	st := Status(ctx, ap, list)
	if len(st) != 2 || st[0].State != "not-applied" {
		t.Fatalf("initial status = %+v", st)
	}
	if err := ApplyAll(ctx, ap, list); err != nil {
		t.Fatal(err)
	}
	st = Status(ctx, ap, list)
	for _, s := range st {
		if s.State != "in-sync" {
			t.Fatalf("after apply: %+v", s)
		}
	}
	// external edit → drift
	if err := ap.Apply(ctx, "smb", "[media]\n path = /elsewhere\n"); err != nil {
		t.Fatal(err)
	}
	st = Status(ctx, ap, list)
	if st[0].State != "drift" || st[1].State != "in-sync" {
		t.Fatalf("drift not detected: %+v", st)
	}
	ap.Fail = context.DeadlineExceeded
	if err := ApplyAll(ctx, ap, list); err == nil {
		t.Fatal("apply failure was swallowed")
	}
}

func TestMemStore(t *testing.T) {
	ctx := context.Background()
	m := &Mem{}
	s, err := m.Put(ctx, share("media", "smb", "/mnt/tank/media"))
	if err != nil || s.ID == "" {
		t.Fatalf("put = %+v, %v", s, err)
	}
	if _, err := m.Put(ctx, share("MEDIA", "smb", "/mnt/tank/other")); err != ErrExists {
		t.Fatalf("duplicate name: %v", err)
	}
	if list, _ := m.List(ctx); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	if err := m.Delete(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, s.ID); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
}

func TestValidateRejectsReservedNamesAndBadPaths(t *testing.T) {
	roots := []string{"/mnt/tank"}
	for _, name := range []string{"global", "Global", "HOMES", "printers"} {
		s := share(name, "smb", "/mnt/tank/a")
		if err := Validate(&s, roots); err == nil {
			t.Fatalf("reserved name %q accepted", name)
		}
	}
	for _, p := range []string{"/mnt/tank/a\n[global]", "/mnt/tank/a\r", "/mnt/tank/a#x", "/mnt/tank/a;x", "/mnt/tank/%U", "/mnt/tank/a\\b", "/mnt/tank/a\x7f"} {
		s := share("x", "smb", p)
		if err := Validate(&s, roots); err == nil {
			t.Fatalf("path %q accepted", p)
		}
	}
	ok := share("x", "smb", "/mnt/tank/My Media")
	if err := Validate(&ok, roots); err != nil {
		t.Fatalf("path with a space rejected: %v", err)
	}
}

func TestExportsApplyOptionsToEveryClient(t *testing.T) {
	a := share("media", "nfs", "/mnt/tank/My Media")
	a.HostsAllow = []string{"192.168.1.0/24", "10.0.0.5"}
	out := RenderExports([]Share{a})
	want := `/mnt/tank/My\040Media 192.168.1.0/24(ro,sync,no_subtree_check,root_squash) 10.0.0.5(ro,sync,no_subtree_check,root_squash) # media`
	if !strings.Contains(out, want) {
		t.Fatalf("export line wrong, want %q in:\n%s", want, out)
	}
}

func TestSambaTimeMachineUsesFruit(t *testing.T) {
	a := share("tm", "smb", "/mnt/tank/tm")
	a.TimeMachine, a.RecycleBin = true, true
	out := RenderSamba([]Share{a})
	if strings.Count(out, "vfs objects") != 1 || !strings.Contains(out, "vfs objects = recycle fruit streams_xattr") {
		t.Fatalf("want exactly one vfs objects line with recycle+fruit+streams_xattr:\n%s", out)
	}
	if !strings.Contains(out, "fruit:time machine = yes") || strings.Contains(out, "\n   time machine") {
		t.Fatalf("time machine must be set through the fruit module:\n%s", out)
	}
	b := share("tm2", "smb", "/mnt/tank/tm2")
	b.TimeMachine, b.RecycleBin = true, false
	if out := RenderSamba([]Share{b}); !strings.Contains(out, "vfs objects = fruit streams_xattr") {
		t.Fatalf("fruit without recycle:\n%s", out)
	}
}

// The renderer's output must be understood by the real Samba parser, not just look right: an unknown parameter is
// only a warning for testparm (it is ignored), which is how "time machine = yes" once went unnoticed.
func TestSambaOutputPassesRealTestparm(t *testing.T) {
	testparm, err := exec.LookPath("testparm")
	if err != nil {
		t.Skip("testparm (Samba) not installed")
	}
	a := share("media", "smb", "/tmp")
	a.Comment, a.ValidUsers, a.ValidGroups = "family; stuff # x", []string{"alice", "bob"}, []string{"staff"}
	a.HostsAllow, a.RecycleBin, a.TimeMachine = []string{"192.168.1.0/24", "10.0.0.5"}, true, true
	b := share("open", "smb", "/tmp")
	b.GuestOK, b.ReadOnly, b.RecycleBin = true, true, false
	c := share("plain", "smb", "/tmp")
	c.RecycleBin = false
	file := filepath.Join(t.TempDir(), "yubeos.conf")
	if err := os.WriteFile(file, []byte(RenderSamba([]Share{a, b, c})), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(testparm, "-s", "--suppress-prompt", file).CombinedOutput()
	if err != nil {
		t.Fatalf("testparm failed: %v\n%s", err, out)
	}
	for _, bad := range []string{"Unknown parameter", "Ignoring", "Unknown"} {
		if strings.Contains(string(out), bad) {
			t.Fatalf("Samba does not understand the generated file (%q):\n%s", bad, out)
		}
	}
	for _, want := range []string{"[media]", "fruit:time machine = yes", "vfs objects = recycle fruit streams_xattr", "[open]", "[plain]"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("testparm output lacks %q:\n%s", want, out)
		}
	}
}
