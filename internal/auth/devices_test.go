package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
)

func TestUABits(t *testing.T) {
	cases := []struct{ ua, fam, os string }{
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) Edg/120", "Edge", "Windows"},
		{"Mozilla/5.0 (Android 14; Mobile) Firefox/130.0", "Firefox", "Android"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Safari/604.1", "Safari", "iOS"},
		{"Mozilla/5.0 (iPad; CPU OS 17_0) Safari/604.1", "Safari", "iOS"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) Chrome/120", "Chrome", "macOS"},
		{"Mozilla/5.0 (X11; Linux x86_64) Firefox/130.0", "Firefox", "Linux"},
		{"Mozilla/5.0 (Linux; Android 13) CriOS/120", "Chrome", "Android"},
		{"curl/8.0", "Other", "Other"},
		{"", "Other", "Other"},
	}
	for _, tc := range cases {
		fam, os := uaBits(tc.ua)
		if fam != tc.fam || os != tc.os {
			t.Errorf("uaBits(%q) = %s / %s, want %s / %s", tc.ua, fam, os, tc.fam, tc.os)
		}
	}
}

func TestTrustedDevicesLifecycle(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all", TrustedDeviceDays: 30}, idents())
	ctx := context.Background()
	c := waClient
	e.enrol(t, "bob", pw) // creates the account row the device points at
	if _, err := e.svc.Login(ctx, "bob", pw, local); err != nil {
		t.Fatal(err)
	}
	tok, id, err := e.svc.createDevice(ctx, "bob", identity.User, c)
	if err != nil || tok == "" || len(id) != 16 {
		t.Fatalf("create: %v %q %q", err, tok, id)
	}
	list, err := e.svc.ListDevices(ctx, "bob", id)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}
	d := list[0]
	if d.ID != id || !d.Current || d.Browser != "Firefox" || d.OS != "Linux" || d.Label != "Firefox on Linux" || d.LastIP != c.IP {
		t.Fatalf("device view: %+v", d)
	}
	if d.ExpiresAt.Sub(d.CreatedAt) != 30*24*time.Hour {
		t.Fatalf("lifetime: %v", d.ExpiresAt.Sub(d.CreatedAt))
	}
	if l, _ := e.svc.ListDevices(ctx, "bob", ""); len(l) != 1 || l[0].Current {
		t.Fatalf("without current id nothing is current: %+v", l)
	}
	if l, _ := e.svc.ListDevices(ctx, "alice", id); len(l) != 0 {
		t.Fatalf("another user must not see it: %+v", l)
	}

	// rejections: short token, wrong user, wrong browser, wrong OS
	if _, _, ok := e.svc.checkDevice(ctx, "bob", "short", c); ok {
		t.Fatal("short token accepted")
	}
	if _, _, ok := e.svc.checkDevice(ctx, "alice", tok, c); ok {
		t.Fatal("another user must not use the token")
	}
	other := c
	other.UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120"
	if _, _, ok := e.svc.checkDevice(ctx, "bob", tok, other); ok {
		t.Fatal("another browser family must not use the token")
	}

	// a session opened through the device
	sessTok, _, err := e.svc.Sessions.Create(ctx, CreateParams{Username: "bob", UID: 1001, Role: identity.User, Origin: netx.Local, IP: c.IP, DeviceID: id, CredEpoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, sessTok); err != nil {
		t.Fatalf("session through the device: %v", err)
	}

	// valid token: rotated
	gotID, newTok, ok := e.svc.checkDevice(ctx, "bob", tok, c)
	if !ok || gotID != id || newTok == "" || newTok == tok {
		t.Fatalf("check: %v %q %q %q", ok, gotID, newTok, tok)
	}
	// previous token in the grace window: accepted, no new rotation
	if _, t2, ok := e.svc.checkDevice(ctx, "bob", tok, c); !ok || t2 != "" {
		t.Fatalf("grace: %v %q", ok, t2)
	}
	// the new token works and rotates again
	if _, t3, ok := e.svc.checkDevice(ctx, "bob", newTok, c); !ok || t3 == "" {
		t.Fatalf("new token: %v %q", ok, t3)
	}
	// the previous token presented after the grace window is reuse: device and its sessions revoked
	e.clk.Advance(deviceGrace + 5*time.Second)
	if _, _, ok := e.svc.checkDevice(ctx, "bob", newTok, c); ok {
		t.Fatal("a rotated token reused after the grace window must be refused")
	}
	if l, _ := e.svc.ListDevices(ctx, "bob", ""); len(l) != 0 {
		t.Fatalf("reuse must revoke the device: %+v", l)
	}
	if _, err := e.svc.Authenticate(ctx, sessTok); err == nil {
		t.Fatal("reuse must revoke the sessions opened through the device")
	}
}

func TestTrustedDeviceRevokeListAndExpiry(t *testing.T) {
	ctx := context.Background()
	e := newEnvCfg(t, Config{Require2FA: "all", TrustedDeviceDays: 30}, idents())
	c := waClient
	e.enrol(t, "bob", pw)
	if _, err := e.svc.Login(ctx, "bob", pw, local); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Sessions.Create(ctx, CreateParams{Username: "alice", UID: 1000, Role: identity.Admin, Origin: netx.Local, CredEpoch: 1}); err != nil {
		t.Fatal(err)
	}

	// createDevice is a no-op when the feature is off
	e0 := newEnvCfg(t, Config{Require2FA: "all"}, idents())
	if tok, id, err := e0.svc.createDevice(ctx, "bob", identity.User, c); err != nil || tok != "" || id != "" {
		t.Fatalf("disabled feature: %v %q %q", err, tok, id)
	}

	// trustDays: 90-day cap, admin-remote cap, feature off
	caps := NewService(Deps{Config: Config{TrustedDeviceDays: 100, AdminRemoteTrustedDeviceDays: 7}})
	if caps.trustDays(identity.Admin, netx.Remote) != 7 || caps.trustDays(identity.Admin, netx.Local) != 90 || caps.trustDays(identity.User, netx.Remote) != 90 {
		t.Fatalf("trustDays caps: %d %d %d", caps.trustDays(identity.Admin, netx.Remote), caps.trustDays(identity.Admin, netx.Local), caps.trustDays(identity.User, netx.Remote))
	}
	if (NewService(Deps{})).trustDays(identity.Admin, netx.Local) != 0 {
		t.Fatal("feature off must grant zero days")
	}

	// revoke one: wrong user, missing, own, twice
	_, id, _ := e.svc.createDevice(ctx, "bob", identity.User, c)
	if ok, _ := e.svc.RevokeDevice(ctx, "alice", id, c); ok {
		t.Fatal("another user must not revoke the device")
	}
	if ok, _ := e.svc.RevokeDevice(ctx, "bob", "no-such-device", c); ok {
		t.Fatal("missing device must report false")
	}
	if ok, err := e.svc.RevokeDevice(ctx, "bob", id, c); !ok || err != nil {
		t.Fatalf("revoke: %v %v", ok, err)
	}
	if ok, _ := e.svc.RevokeDevice(ctx, "bob", id, c); ok {
		t.Fatal("revoked device must report false")
	}

	// revoke all
	_, id1, _ := e.svc.createDevice(ctx, "bob", identity.User, c)
	_, id2, _ := e.svc.createDevice(ctx, "alice", identity.Admin, c)
	if err := e.svc.RevokeAllDevices(ctx, "bob", "test"); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.svc.ListDevices(ctx, "bob", ""); len(l) != 0 {
		t.Fatalf("bob still has devices: %+v", l)
	}
	if l, _ := e.svc.ListDevices(ctx, "alice", ""); len(l) != 1 || l[0].ID != id2 {
		t.Fatalf("alice's device must survive bob's revoke-all: %+v", l)
	}
	_ = id1

	// expiry
	e1 := newEnvCfg(t, Config{Require2FA: "all", TrustedDeviceDays: 1}, idents())
	e1.enrol(t, "bob", pw)
	if _, err := e1.svc.Login(ctx, "bob", pw, local); err != nil {
		t.Fatal(err)
	}
	tok, _, err := e1.svc.createDevice(ctx, "bob", identity.User, c)
	if err != nil {
		t.Fatal(err)
	}
	e1.clk.Advance(25 * time.Hour)
	if _, _, ok := e1.svc.checkDevice(ctx, "bob", tok, c); ok {
		t.Fatal("an expired device must be refused")
	}
	if l, _ := e1.svc.ListDevices(ctx, "bob", ""); len(l) != 0 {
		t.Fatalf("an expired device must not be listed: %+v", l)
	}
	tok2, _, _ := e1.svc.createDevice(ctx, "bob", identity.User, c)
	if !strings.HasPrefix(tok2, "") || len(tok2) < 32 {
		t.Fatalf("unexpected token %q", tok2)
	}
}
