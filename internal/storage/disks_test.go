package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWholeDisk(t *testing.T) {
	for in, want := range map[string]string{
		"/dev/sda":             "/dev/sda",
		"/dev/sda3":            "/dev/sda",
		"/dev/sdaa12":          "/dev/sdaa",
		"/dev/vdb1":            "/dev/vdb",
		"/dev/xvda2":           "/dev/xvda",
		"/dev/nvme0n1":         "/dev/nvme0n1",
		"/dev/nvme0n1p2":       "/dev/nvme0n1",
		"/dev/nvme10n2p11":     "/dev/nvme10n2",
		"/dev/mmcblk0":         "/dev/mmcblk0",
		"/dev/mmcblk0p1":       "/dev/mmcblk0",
		"/dev/mapper/vg0-root": "/dev/mapper/vg0-root",
		"/dev/mapper/data1":    "/dev/mapper/data1",
		"tmpfs":                "tmpfs",
	} {
		if got := wholeDisk(in); got != want {
			t.Errorf("wholeDisk(%q) = %q, want %q", in, got, want)
		}
	}
}

// fakeSys builds a minimal /sys/block tree: disk name → partitions, plus optional holders per partition.
type fakeSys struct{ root string }

func (f fakeSys) mk(t *testing.T, rel string, content string) {
	t.Helper()
	p := filepath.Join(f.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fakeSys) disk(t *testing.T, name string, parts ...string) {
	t.Helper()
	f.mk(t, "block/"+name+"/size", "1000000\n")
	f.mk(t, "block/"+name+"/queue/rotational", "0\n")
	f.mk(t, "block/"+name+"/removable", "0\n")
	if err := os.MkdirAll(filepath.Join(f.root, "block", name, "device"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range parts {
		f.mk(t, "block/"+name+"/"+p+"/partition", "1\n")
	}
}

func inventory(t *testing.T, f fakeSys, mounts string) map[string]Disk {
	t.Helper()
	mf := filepath.Join(f.root, "mounts")
	if err := os.WriteFile(mf, []byte(mounts), 0o644); err != nil {
		t.Fatal(err)
	}
	disks, err := SysFS{SysRoot: f.root, Mounts: mf, ByIDDir: filepath.Join(f.root, "no-by-id")}.Disks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Disk{}
	for _, d := range disks {
		out[d.Device] = d
	}
	return out
}

func TestInventoryFlagsNVMeRootAsBoot(t *testing.T) {
	f := fakeSys{t.TempDir()}
	f.disk(t, "nvme0n1", "nvme0n1p1", "nvme0n1p2")
	f.disk(t, "mmcblk0", "mmcblk0p1")
	f.disk(t, "sdb")
	inv := inventory(t, f, "/dev/nvme0n1p2 / ext4 rw 0 0\n/dev/nvme0n1p1 /boot/efi vfat rw 0 0\n/dev/mmcblk0p1 /srv/sd ext4 rw 0 0\n")
	if d := inv["/dev/nvme0n1"]; !d.Boot || len(d.Mountpoints) != 2 {
		t.Fatalf("nvme boot disk not detected: %+v", d)
	}
	if d := inv["/dev/mmcblk0"]; d.Boot || len(d.Mountpoints) != 1 {
		t.Fatalf("mmc mount not attributed: %+v", d)
	}
	if d := inv["/dev/sdb"]; d.Boot || len(d.Mountpoints) != 0 {
		t.Fatalf("free disk misreported: %+v", d)
	}
	// and the pool-creation guard refuses them
	disks := []Disk{inv["/dev/nvme0n1"], inv["/dev/mmcblk0"], inv["/dev/sdb"]}
	for _, d := range disks[:2] {
		d.ID = d.Device
		if _, err := ValidatePoolSpec(PoolSpec{Name: "tank", Layout: "stripe", Disks: []string{d.ID}}, []Disk{d}); err == nil {
			t.Fatalf("pool on %s accepted", d.Device)
		}
	}
}

func TestInventoryFollowsDeviceMapperHolders(t *testing.T) {
	f := fakeSys{t.TempDir()}
	f.disk(t, "sda", "sda1", "sda2")
	f.disk(t, "sdb", "sdb1")
	f.disk(t, "sdc")
	// root on LVM on LUKS on sda2: sda2 → dm-0 (crypt) → dm-1 (vg-root, mounted)
	if err := os.MkdirAll(filepath.Join(f.root, "block/sda/sda2/holders/dm-0"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mk(t, "block/dm-0/dm/name", "luks-sda2\n")
	if err := os.MkdirAll(filepath.Join(f.root, "block/dm-0/holders/dm-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mk(t, "block/dm-1/dm/name", "vg-root\n")
	// sdb1 is an LVM physical volume with no mounted volume
	if err := os.MkdirAll(filepath.Join(f.root, "block/sdb/sdb1/holders/dm-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mk(t, "block/dm-2/dm/name", "vg-data\n")
	inv := inventory(t, f, "/dev/mapper/vg-root / ext4 rw 0 0\n")
	if d := inv["/dev/sda"]; !d.Boot {
		t.Fatalf("root on LVM/LUKS not attributed to the physical disk: %+v", d)
	}
	if d := inv["/dev/sdb"]; len(d.Mountpoints) != 1 || d.Mountpoints[0] != "holder:dm-2" {
		t.Fatalf("unmounted LVM member must still count as in use: %+v", d)
	}
	if d := inv["/dev/sdc"]; len(d.Mountpoints) != 0 || d.Boot {
		t.Fatalf("free disk misreported: %+v", d)
	}
}
