//go:build vmlab

package privd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// TestVMLabSmoke exercises the real libvirt/QEMU path end to end: create a domain with a qcow2 disk, wait for it
// to run, open and kill its serial console, stop it and delete it (disks included). It runs the typed methods
// in-process (privd.Direct) as uid 0, without the daemon or an HTTP session.
//
// Needs a host with libvirt, QEMU/KVM and /dev/kvm; it skips everywhere else. Run it with `make vm-test`.
func TestVMLabSmoke(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("vm lab smoke needs root: libvirt talks on qemu:///system")
	}
	for _, bin := range []string{"virsh", "qemu-img"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not installed", bin)
		}
	}
	if out, err := exec.Command("virsh", "-c", "qemu:///system", "list", "--all", "--name").CombinedOutput(); err != nil {
		t.Skipf("libvirt is not reachable: %s", out)
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		t.Skip("no /dev/kvm: a KVM domain cannot start here")
	}

	srv := NewServer(nil)
	RegisterVMs(srv)
	caller := Direct{Server: srv, UID: 0}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var host struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
		Version   string `json:"version"`
	}
	if err := caller.Call(ctx, "vm.host", priv.Meta{}, nil, &host); err != nil {
		t.Fatalf("vm.host: %v", err)
	}
	if !host.Available {
		t.Fatalf("host not available: %s", host.Reason)
	}
	t.Logf("hypervisor: %s", host.Version)

	name := fmt.Sprintf("yubeos-smoke-%d", os.Getpid())
	var created struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Disks []struct {
			Path string `json:"path"`
		} `json:"disks"`
	}
	t.Cleanup(func() {
		_ = caller.Call(context.Background(), "vm.delete", priv.Meta{}, map[string]string{"name": name}, nil)
	})
	params := map[string]any{
		"name": name, "os": "Yubeos smoke", "vcpus": 1, "memoryMiB": 512, "diskGiB": 1,
		"gpu": "none", "start": true,
	}
	if err := caller.Call(ctx, "vm.create", priv.Meta{}, params, &created); err != nil {
		t.Fatalf("vm.create: %v", err)
	}
	if created.Name != name || len(created.Disks) != 1 {
		t.Fatalf("unexpected created domain: %+v", created)
	}
	t.Logf("created %s (%s) with disk %s", created.Name, created.State, created.Disks[0].Path)

	// `virsh start` returns before the domain reaches "running": poll the list like the API does.
	deadline := time.Now().Add(30 * time.Second)
	state := ""
	for time.Now().Before(deadline) {
		var list struct {
			Items []struct {
				Name  string `json:"name"`
				State string `json:"state"`
			} `json:"items"`
		}
		if err := caller.Call(ctx, "vm.list", priv.Meta{}, nil, &list); err != nil {
			t.Fatalf("vm.list: %v", err)
		}
		for _, item := range list.Items {
			if item.Name == name {
				state = item.State
			}
		}
		if state == "running" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if state != "running" {
		t.Fatalf("domain did not start (last state %q)", state)
	}

	var con struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	if err := caller.Call(ctx, "vm.console", priv.Meta{}, map[string]any{"name": name, "cols": 120, "rows": 32}, &con); err != nil {
		t.Fatalf("vm.console: %v", err)
	}
	if con.ID == "" {
		t.Fatal("vm.console returned no session id")
	}
	if err := caller.Call(ctx, "vm.console.resize", priv.Meta{}, map[string]any{"id": con.ID, "cols": 100, "rows": 30}, nil); err != nil {
		t.Fatalf("vm.console.resize: %v", err)
	}
	if err := caller.Call(ctx, "vm.console.kill", priv.Meta{}, map[string]string{"id": con.ID}, nil); err != nil {
		t.Fatalf("vm.console.kill: %v", err)
	}
	t.Logf("serial console opened (pid %d) and closed", con.Pid)

	if err := caller.Call(ctx, "vm.action", priv.Meta{}, map[string]string{"name": name, "action": "stop"}, nil); err != nil {
		t.Fatalf("vm.action stop: %v", err)
	}
	if err := caller.Call(ctx, "vm.delete", priv.Meta{}, map[string]string{"name": name}, nil); err != nil {
		t.Fatalf("vm.delete: %v", err)
	}

	var after struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := caller.Call(ctx, "vm.list", priv.Meta{}, nil, &after); err != nil {
		t.Fatalf("vm.list after delete: %v", err)
	}
	for _, item := range after.Items {
		if item.Name == name {
			t.Fatalf("%s is still defined after delete", name)
		}
	}
	for _, disk := range created.Disks {
		if _, err := os.Stat(disk.Path); !os.IsNotExist(err) {
			t.Fatalf("disk %s still exists after delete", disk.Path)
		}
	}
}
