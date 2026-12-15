//go:build linux

package privd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

const fakeVirsh = `#!/bin/sh
cmd=$3
case "$cmd" in
version)
  if [ -n "$FAKE_VERSION_FAIL" ]; then echo "failed to connect to the hypervisor"; exit 1; fi
  if [ -n "$FAKE_VERSION_TEXT" ]; then printf "%s" "$FAKE_VERSION_TEXT"; else printf "Compiled against library: libvirt 10.0.0\nRunning hypervisor: QEMU 8.2.0\n"; fi ;;
list)
  if [ -n "$FAKE_LIST_FAIL" ]; then echo "list failed"; exit 1; fi
  printf "%s" "$FAKE_LIST" ;;
dumpxml)
  if [ -n "$FAKE_DUMPXML_FAIL" ]; then echo "no domain"; exit 1; fi
  printf "%s" "$FAKE_XML" ;;
domstate)
  if [ -n "$FAKE_STATE_FAIL" ]; then echo "error: failed to get domain"; exit 1; fi
  printf "%s" "${FAKE_STATE:-running}" ;;
dominfo)
  if [ -n "$FAKE_DOMINFO_FAIL" ]; then exit 1; fi
  printf "Autostart:       %s\n" "${FAKE_AUTOSTART:-enable}" ;;
domstats)
  if [ -n "$FAKE_STATS_FAIL" ]; then exit 1; fi
  printf "%s" "$FAKE_STATS" ;;
console) exec sleep 30 ;;
define|start|shutdown|destroy|reboot|undefine)
  if [ -n "$FAKE_CMD_FAIL" ] && [ "$FAKE_CMD_FAIL" = "$cmd" ]; then echo "$cmd failed"; exit 1; fi
  echo "$cmd ok" ;;
esac
`

const fakeQemuImg = `#!/bin/sh
if [ -n "$FAKE_QEMUIMG_FAIL" ]; then echo "qemu-img failed"; exit 1; fi
if [ "$1" = "create" ]; then : > "$6"; fi
`

// fakeBins puts a shell script named virsh (and qemu-img) first on PATH; the script answers from FAKE_* variables.
func fakeBins(t *testing.T, withQemuImg bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "virsh"), []byte(fakeVirsh), 0o755); err != nil {
		t.Fatal(err)
	}
	if withQemuImg {
		if err := os.WriteFile(filepath.Join(dir, "qemu-img"), []byte(fakeQemuImg), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

// vmDirs points the module at scratch directories and returns them.
func vmDirs(t *testing.T) (disk, iso string) {
	t.Helper()
	disk, iso = t.TempDir(), t.TempDir()
	oldDisk, oldISO := vmDiskDir, vmISODir
	vmDiskDir, vmISODir = disk, iso
	t.Cleanup(func() { vmDiskDir, vmISODir = oldDisk, oldISO })
	return disk, iso
}

func vmXML(disk string) string {
	return `<domain type='kvm'>
  <name>vm1</name>
  <title>Debian 13</title>
  <memory unit='MiB'>2048</memory>
  <vcpu>2</vcpu>
  <devices>
    <disk type='file' device='disk'><source file='` + disk + `'/><target dev='vda'/></disk>
    <disk type='file' device='disk'><source file=''/></disk>
    <disk type='file' device='cdrom'><source file='/var/lib/yubeos/isos/debian.iso'/></disk>
    <video><model type='virtio'><acceleration accel3d='yes'/></model></video>
  </devices>
</domain>`
}

// vmItems round-trips the list answer through JSON, because the handler returns an anonymous struct type.
func vmItems(t *testing.T, res any) []vmInfo {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Items []vmInfo `json:"items"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}

func TestVMHelpers(t *testing.T) {
	for _, tc := range []struct {
		v    int64
		unit string
		want int64
	}{{1, "GiB", 1024}, {2, "gb", 2048}, {512, "MiB", 512}, {3, "", 3}, {2048, "KiB", 2}, {1 << 20, "b", 1}, {7, "weird", 7}} {
		if got := memoryMiB(tc.v, tc.unit); got != tc.want {
			t.Errorf("memoryMiB(%d, %q) = %d, want %d", tc.v, tc.unit, got, tc.want)
		}
	}
	for in, want := range map[string]string{"shut off": "stopped", "": "stopped", " running\n": "running", "paused": "paused", "crashed": "crashed", "pmsuspended": "paused", "weird": "unknown"} {
		if got := normalizeVMState(in); got != want {
			t.Errorf("normalizeVMState(%q) = %q, want %q", in, got, want)
		}
	}
	if !autostartEnabled("Id: 1\nAutostart:       enable\n") || autostartEnabled("Autostart:       disable\n") || autostartEnabled("nothing") {
		t.Error("autostartEnabled wrong")
	}
	if got := hypervisorVersion("Compiled x\nRunning hypervisor: QEMU 8.2.0\nMore"); got != "QEMU 8.2.0" {
		t.Errorf("hypervisorVersion: %q", got)
	}
	if got := hypervisorVersion("first line\nsecond"); got != "first line" {
		t.Errorf("hypervisorVersion fallback: %q", got)
	}
	if got := xmlEscape("a<b&c"); got != "a&lt;b&amp;c" {
		t.Errorf("xmlEscape: %q", got)
	}
	if detectGPU(domainXML{}) != gpuNone {
		t.Error("no video means gpu none")
	}
	doc := domainDocument(vmCreateInput{Name: "vm1", OS: "My <OS>", VCPUs: 2, MemoryMiB: 512, GPU: gpuVirgl}, []string{"/d/a.qcow2", "/d/b.qcow2"}, "/i/x.iso")
	for _, want := range []string{"<name>vm1</name>", "<title>My &lt;OS&gt;</title>", "dev='cdrom'", "dev='sda'", "dev='vda'", "dev='vdb'", "/i/x.iso", "accel3d='yes'"} {
		if !strings.Contains(doc, want) {
			t.Errorf("domain XML misses %q", want)
		}
	}
	plain := domainDocument(vmCreateInput{Name: "vm1", VCPUs: 1, MemoryMiB: 256, GPU: gpuNone}, []string{"/d/a.qcow2"}, "")
	if strings.Contains(plain, "cdrom") || strings.Contains(plain, "video") || strings.Contains(plain, "title") {
		t.Errorf("plain domain has extras:\n%s", plain)
	}
	virtio := domainDocument(vmCreateInput{Name: "vm1", VCPUs: 1, MemoryMiB: 256, GPU: gpuVirtio}, []string{"/d/a.qcow2"}, "")
	if !strings.Contains(virtio, "<video><model type='virtio'/></video>") {
		t.Errorf("virtio video missing:\n%s", virtio)
	}
}

func TestVMHostAndListWithFakeBinaries(t *testing.T) {
	ctx := context.Background()
	disk, iso := vmDirs(t)

	// no virsh on PATH
	t.Setenv("PATH", t.TempDir())
	h, err := vmHostInfo(ctx, priv.Meta{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	host := h.(vmHost)
	if host.Available || !strings.Contains(host.Reason, "not installed") || host.DiskDir != disk || host.ISODir != iso {
		t.Fatalf("host without virsh: %+v", host)
	}
	if _, err := vmConsoleOpen(ctx, priv.Meta{}, json.RawMessage(`{"name":"vm1","cols":80,"rows":24}`)); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("console without virsh: %v", err)
	}

	fakeBins(t, true)
	if err := os.WriteFile(filepath.Join(iso, "debian.iso"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(iso, "notes.txt"), []byte("x"), 0o644)
	_ = os.Mkdir(filepath.Join(iso, "dir.iso"), 0o755)

	t.Setenv("FAKE_VERSION_FAIL", "1")
	h, _ = vmHostInfo(ctx, priv.Meta{}, nil)
	if host = h.(vmHost); host.Available || !strings.Contains(host.Reason, "libvirt is not reachable") {
		t.Fatalf("version fail: %+v", host)
	}
	t.Setenv("FAKE_VERSION_FAIL", "")
	t.Setenv("FAKE_LIST_FAIL", "1")
	h, _ = vmHostInfo(ctx, priv.Meta{}, nil)
	if host = h.(vmHost); host.Available || !strings.Contains(host.Reason, "daemon is not reachable") {
		t.Fatalf("list fail: %+v", host)
	}
	t.Setenv("FAKE_LIST_FAIL", "")
	h, err = vmHostInfo(ctx, priv.Meta{}, nil)
	host = h.(vmHost)
	if err != nil || !host.Available || host.Version != "QEMU 8.2.0" || len(host.ISOs) != 1 || host.ISOs[0].Name != "debian.iso" {
		t.Fatalf("host: %v %+v", err, host)
	}

	// list: two domains, running, with stats
	diskFile := filepath.Join(disk, "vm1.qcow2")
	if err := os.WriteFile(diskFile, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LIST", "vm1\nvm2\n\n")
	t.Setenv("FAKE_XML", vmXML(diskFile))
	t.Setenv("FAKE_STATS", "cpu.time=1\nballoon.rss=1048576\nblock.0.name=vda\nblock.0.path="+diskFile+"\nblock.0.allocation=1073741824\nblock.9.path=/x\nblock.bad\nnot-a-pair\n")
	t.Setenv("FAKE_AUTOSTART", "enable")
	res, err := vmList(ctx, priv.Meta{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := vmItems(t, res)
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	it := items[0]
	if it.Name != "vm1" || it.State != "running" || it.VCPUs != 2 || it.MemoryMiB != 2048 || it.OS != "Debian 13" || it.GPU != gpuVirgl || !it.Autostart {
		t.Fatalf("item: %+v", it)
	}
	if it.ISO != "debian.iso" || it.DiskPath != diskFile || len(it.Disks) != 1 || it.Disks[0].SizeGiB <= 0 || it.Disks[0].UsedGiB < 1 {
		t.Fatalf("disks: %+v", it)
	}
	if it.Stats.MemUsedMiB != 1024 || it.Stats.CPUPct != 0 {
		t.Fatalf("stats: %+v", it)
	}
	// second sample: CPU percent is now computed (first sample stored)
	t.Setenv("FAKE_STATS", "cpu.time=5000000000\nballoon.rss=1048576\n")
	t.Setenv("FAKE_DOMINFO_FAIL", "1")
	res, _ = vmList(ctx, priv.Meta{}, nil)
	it = vmItems(t, res)[0]
	if it.State != "running" || it.Autostart || it.Stats.CPUPct <= 0 || it.Stats.CPUPct > 3200 {
		t.Fatalf("second sample: %+v", it)
	}
	t.Setenv("FAKE_STATE", "paused")
	if info, _ := inspectVM(ctx, "vm1"); info.State != "paused" || info.Stats.CPUPct != 0 {
		t.Fatalf("paused domain must not report CPU: %+v", info)
	}

	// errors: name listing and domain XML
	t.Setenv("FAKE_LIST_FAIL", "1")
	if _, err := vmList(ctx, priv.Meta{}, nil); err == nil {
		t.Fatal("list must fail")
	}
	t.Setenv("FAKE_LIST_FAIL", "")
	t.Setenv("FAKE_DUMPXML_FAIL", "1")
	if _, err := vmList(ctx, priv.Meta{}, nil); err == nil {
		t.Fatal("dumpxml must fail")
	}
	t.Setenv("FAKE_DUMPXML_FAIL", "")
	t.Setenv("FAKE_XML", "<not-xml")
	if _, err := inspectVM(ctx, "vm1"); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("bad XML: %v", err)
	}
	// no state, no dominfo, no stats: the defaults still produce an entry
	t.Setenv("FAKE_XML", `<domain><name>vm1</name><memory unit='GiB'>1</memory><description>Fallback OS</description></domain>`)
	t.Setenv("FAKE_STATE_FAIL", "1")
	t.Setenv("FAKE_STATS_FAIL", "1")
	if info, err := inspectVM(ctx, "vm1"); err != nil || info.OS != "Fallback OS" || info.MemoryMiB != 1024 || info.State != "" || info.GPU != gpuNone || info.Disks == nil {
		t.Fatalf("minimal domain: %v %+v", err, info)
	}
}

func TestVMCreateWithFakeBinaries(t *testing.T) {
	ctx := context.Background()
	disk, iso := vmDirs(t)
	fakeBins(t, true)
	if err := os.WriteFile(filepath.Join(iso, "debian.iso"), []byte("iso"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Mkdir(filepath.Join(iso, "dir.iso"), 0o755)
	diskFile := filepath.Join(disk, "vm1.qcow2")
	t.Setenv("FAKE_XML", vmXML(diskFile))
	t.Setenv("FAKE_LIST", "")
	mk := func(m map[string]any) json.RawMessage {
		b, _ := json.Marshal(m)
		return b
	}
	good := func() map[string]any {
		return map[string]any{"name": "vm1", "os": "Test", "vcpus": 2, "memoryMiB": 1024, "diskGiB": 5, "gpu": "virtio"}
	}

	// validation
	for name, patch := range map[string]map[string]any{
		"bad name":       {"name": "Bad_Name"},
		"dashes name":    {"name": "a-"},
		"vcpus low":      {"vcpus": 0},
		"vcpus high":     {"vcpus": 33},
		"memory low":     {"memoryMiB": 128},
		"memory high":    {"memoryMiB": 1 << 20},
		"disk low":       {"diskGiB": 0},
		"disk high":      {"diskGiB": 5000},
		"too many disks": {"extraDiskGiB": []int{1, 2, 3, 4}},
		"extra disk bad": {"extraDiskGiB": []int{1, 0}},
		"bad gpu":        {"gpu": "svga"},
		"bad os":         {"os": "line\nbreak"},
		"long os":        {"os": strings.Repeat("x", 61)},
		"iso traversal":  {"iso": "../escape.iso"},
		"iso extension":  {"iso": "debian.img"},
		"iso dot":        {"iso": ".hidden.iso"},
		"iso missing":    {"iso": "missing.iso"},
		"iso is a dir":   {"iso": "dir.iso"},
	} {
		in := good()
		for k, v := range patch {
			in[k] = v
		}
		if _, err := vmCreate(ctx, priv.Meta{}, mk(in)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	// duplicate domain name
	t.Setenv("FAKE_LIST", "vm1\n")
	if _, err := vmCreate(ctx, priv.Meta{}, mk(good())); err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "vm1") {
		t.Fatalf("duplicate: %v", err)
	}
	t.Setenv("FAKE_LIST", "")

	// qemu-img is required
	dirOnlyVirsh := fakeBins(t, false)
	t.Setenv("PATH", dirOnlyVirsh)
	if _, err := vmCreate(ctx, priv.Meta{}, mk(good())); err == nil || !strings.Contains(err.Error(), "qemu-img") {
		t.Fatalf("without qemu-img: %v", err)
	}
	fakeBins(t, true)

	// a disk with the name already exists
	if err := os.WriteFile(diskFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := vmCreate(ctx, priv.Meta{}, mk(good())); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("disk exists: %v", err)
	}
	_ = os.Remove(diskFile)

	// qemu-img failure; nothing is left behind
	t.Setenv("FAKE_QEMUIMG_FAIL", "1")
	if _, err := vmCreate(ctx, priv.Meta{}, mk(good())); err == nil || !strings.Contains(err.Error(), "cannot create the disk") {
		t.Fatalf("qemu-img fail: %v", err)
	}
	t.Setenv("FAKE_QEMUIMG_FAIL", "")

	// define failure cleans the disks
	t.Setenv("FAKE_CMD_FAIL", "define")
	if _, err := vmCreate(ctx, priv.Meta{}, mk(good())); err == nil || !strings.Contains(err.Error(), "cannot define") {
		t.Fatalf("define fail: %v", err)
	}
	t.Setenv("FAKE_CMD_FAIL", "")
	if _, err := os.Stat(diskFile); !os.IsNotExist(err) {
		t.Fatalf("cleanup after define failure left %s", diskFile)
	}

	// start failure: the domain is undefined and the disks removed
	t.Setenv("FAKE_CMD_FAIL", "start")
	in := good()
	in["start"] = true
	if _, err := vmCreate(ctx, priv.Meta{}, mk(in)); err == nil || !strings.Contains(err.Error(), "cannot start") {
		t.Fatalf("start fail: %v", err)
	}
	t.Setenv("FAKE_CMD_FAIL", "")
	if _, err := os.Stat(diskFile); !os.IsNotExist(err) {
		t.Fatalf("cleanup after start failure left %s", diskFile)
	}

	// success with an extra disk, an ISO and start
	in = good()
	in["extraDiskGiB"] = []int{2}
	in["iso"] = "debian.iso"
	in["start"] = true
	in["gpu"] = ""
	res, err := vmCreate(ctx, priv.Meta{}, mk(in))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	info := res.(vmInfo)
	if info.Name != "vm1" || info.State != "running" {
		t.Fatalf("created: %+v", info)
	}
	for _, path := range []string{diskFile, filepath.Join(disk, "vm1.data1.qcow2")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("disk %s missing: %v", path, err)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(disk, "*.xml")); len(m) != 0 {
		t.Errorf("temporary XML left behind: %v", m)
	}
}

func TestVMActionAndDeleteWithFakeBinaries(t *testing.T) {
	ctx := context.Background()
	disk, _ := vmDirs(t)
	fakeBins(t, true)
	mk := func(m map[string]any) json.RawMessage {
		b, _ := json.Marshal(m)
		return b
	}

	// action validation and errors
	for name, tc := range map[string]struct {
		in   map[string]string
		fail string
		want string
	}{
		"bad name":     {map[string]string{"name": "Bad", "action": "start"}, "", "invalid virtual"},
		"bad action":   {map[string]string{"name": "vm1", "action": "pause"}, "", "action must be"},
		"not found":    {map[string]string{"name": "vm1", "action": "start"}, "state", "not found"},
		"already on":   {map[string]string{"name": "vm1", "action": "start"}, "", "already running"},
		"not running":  {map[string]string{"name": "vm1", "action": "stop"}, "", "not running"},
		"command fail": {map[string]string{"name": "vm1", "action": "reboot"}, "cmd", "failed"},
	} {
		t.Setenv("FAKE_STATE_FAIL", "")
		t.Setenv("FAKE_STATE", "running")
		t.Setenv("FAKE_CMD_FAIL", "")
		switch tc.fail {
		case "state":
			t.Setenv("FAKE_STATE_FAIL", "1")
		case "cmd":
			t.Setenv("FAKE_CMD_FAIL", "reboot")
		}
		if tc.in["action"] == "stop" {
			t.Setenv("FAKE_STATE", "shut off")
		}
		_, err := vmAction(ctx, priv.Meta{}, mk(map[string]any{"name": tc.in["name"], "action": tc.in["action"]}))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
	t.Setenv("FAKE_STATE_FAIL", "")
	t.Setenv("FAKE_CMD_FAIL", "")
	t.Setenv("FAKE_STATE", "running")
	for _, action := range []string{"shutdown", "stop", "reboot"} {
		out, err := vmAction(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1", "action": action}))
		if err != nil || out.(map[string]string)["action"] != action {
			t.Errorf("action %s: %v %v", action, out, err)
		}
	}
	t.Setenv("FAKE_STATE", "shut off")
	if out, err := vmAction(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1", "action": "start"})); err != nil || out.(map[string]string)["name"] != "vm1" {
		t.Errorf("start: %v %v", out, err)
	}

	// delete
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "Bad"})); err == nil {
		t.Error("delete bad name accepted")
	}
	t.Setenv("FAKE_LIST", "")
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1"})); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("delete missing: %v", err)
	}
	t.Setenv("FAKE_LIST", "vm1\nother\n")
	primary := filepath.Join(disk, "vm1.qcow2")
	extra := filepath.Join(disk, "vm1.data1.qcow2")
	xmlFile := filepath.Join(disk, ".vm1.xml")
	for _, p := range []string{primary, extra, xmlFile} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a running domain is stopped first, then undefined; the files this module owns are removed
	t.Setenv("FAKE_STATE", "running")
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1"})); err != nil {
		t.Fatalf("delete running: %v", err)
	}
	for _, p := range []string{primary, extra, xmlFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s must be removed", p)
		}
	}
	// undefine failure
	t.Setenv("FAKE_STATE", "shut off")
	t.Setenv("FAKE_CMD_FAIL", "undefine")
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1"})); err == nil || !strings.Contains(err.Error(), "cannot undefine") {
		t.Errorf("undefine fail: %v", err)
	}
	t.Setenv("FAKE_CMD_FAIL", "")
	// the primary disk cannot be removed (it is a non-empty directory): the error names it
	if err := os.Mkdir(primary, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(primary, "keep"), []byte("x"), 0o644)
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1"})); err == nil || !strings.Contains(err.Error(), "disk could not be deleted") {
		t.Errorf("disk removal fail: %v", err)
	}
	_ = os.RemoveAll(primary)
	// primary already absent: still fine
	if _, err := vmDelete(ctx, priv.Meta{}, mk(map[string]any{"name": "vm1"})); err != nil {
		t.Errorf("delete without disk: %v", err)
	}
}

func TestVMConsoleWithFakeBinaries(t *testing.T) {
	ctx := context.Background()
	vmDirs(t)
	fakeBins(t, true)
	t.Setenv("FAKE_STATE", "running")
	raw := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}

	if _, err := vmConsoleOpen(ctx, priv.Meta{}, raw(map[string]any{"name": "Bad", "cols": 80, "rows": 24})); err == nil {
		t.Error("bad name accepted")
	}
	if _, err := vmConsoleOpen(ctx, priv.Meta{}, raw(map[string]any{"name": "vm1", "cols": 0, "rows": 24})); err == nil {
		t.Error("zero cols accepted")
	}
	t.Setenv("FAKE_STATE_FAIL", "1")
	if _, err := vmConsoleOpen(ctx, priv.Meta{}, raw(map[string]any{"name": "vm1", "cols": 80, "rows": 24})); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("state fail: %v", err)
	}
	t.Setenv("FAKE_STATE_FAIL", "")
	t.Setenv("FAKE_STATE", "shut off")
	if _, err := vmConsoleOpen(ctx, priv.Meta{}, raw(map[string]any{"name": "vm1", "cols": 80, "rows": 24})); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("stopped: %v", err)
	}
	t.Setenv("FAKE_STATE", "running")
	out, err := vmConsoleOpen(ctx, priv.Meta{}, raw(map[string]any{"name": "vm1", "cols": 80, "rows": 24}))
	if err != nil {
		t.Fatalf("console open: %v", err)
	}
	res := out.(*vmConsoleResult)
	if res.ID == "" || res.Pid <= 0 || res.fd == nil {
		t.Fatalf("console result: %+v", res)
	}
	fd := res.TakeFD()
	if fd == nil || res.TakeFD() != nil {
		t.Fatal("TakeFD must hand out the descriptor once")
	}
	_ = fd.Close()
	t.Cleanup(func() {
		_, _ = vmConsoleKill(ctx, priv.Meta{}, raw(map[string]any{"id": res.ID}))
	})

	// resize
	if _, err := vmConsoleResize(ctx, priv.Meta{}, json.RawMessage(`{`)); err == nil {
		t.Error("bad JSON accepted")
	}
	if _, err := vmConsoleResize(ctx, priv.Meta{}, raw(map[string]any{"id": res.ID, "cols": 0, "rows": 24})); err == nil {
		t.Error("zero cols accepted")
	}
	if _, err := vmConsoleResize(ctx, priv.Meta{}, raw(map[string]any{"id": "nope", "cols": 100, "rows": 30})); err == nil || !strings.Contains(err.Error(), "no such console") {
		t.Errorf("unknown console: %v", err)
	}
	if _, err := vmConsoleResize(ctx, priv.Meta{}, raw(map[string]any{"id": res.ID, "cols": 100, "rows": 30})); err != nil {
		t.Errorf("resize: %v", err)
	}

	// kill: bad JSON, unknown id (idempotent), then the live one
	if _, err := vmConsoleKill(ctx, priv.Meta{}, json.RawMessage(`{`)); err == nil {
		t.Error("bad JSON accepted")
	}
	if _, err := vmConsoleKill(ctx, priv.Meta{}, raw(map[string]any{"id": "nope"})); err != nil {
		t.Errorf("unknown console kill: %v", err)
	}
	if _, err := vmConsoleKill(ctx, priv.Meta{}, raw(map[string]any{"id": res.ID})); err != nil {
		t.Errorf("kill: %v", err)
	}
	vmConsoles.mu.Lock()
	_, still := vmConsoles.m[res.ID]
	vmConsoles.mu.Unlock()
	if still {
		t.Error("killed console must leave the registry")
	}
}

func TestCPUPercent(t *testing.T) {
	cpuSamples.Lock()
	old := cpuSamples.m
	cpuSamples.m = map[string]cpuSample{}
	cpuSamples.Unlock()
	t.Cleanup(func() {
		cpuSamples.Lock()
		cpuSamples.m = old
		cpuSamples.Unlock()
	})
	if p := cpuPercent("vm", 1e9); p != 0 {
		t.Fatalf("first sample: %v", p)
	}
	time.Sleep(20 * time.Millisecond)
	if p := cpuPercent("vm", 0); p != 0 {
		t.Fatalf("zero counter: %v", p)
	}
	time.Sleep(20 * time.Millisecond)
	if p := cpuPercent("vm", 10e9); p <= 0 || p > 3200 {
		t.Fatalf("second sample: %v", p)
	}
	// a counter that went backwards reports zero
	if p := cpuPercent("vm", 10e9); p != 0 {
		t.Fatalf("same counter: %v", p)
	}
	// impossible rate is capped
	time.Sleep(20 * time.Millisecond)
	if p := cpuPercent("vm", 1e18); p != 3200 {
		t.Fatalf("cap: %v", p)
	}
	// a clock that did not move reports zero
	cpuSamples.Lock()
	cpuSamples.m["same"] = cpuSample{at: time.Now().Add(time.Hour), ns: 5}
	cpuSamples.Unlock()
	if p := cpuPercent("same", 10); p != 0 {
		t.Fatalf("negative elapsed: %v", p)
	}
}
