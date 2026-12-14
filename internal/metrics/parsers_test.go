package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// fixture writes a fake /proc and /sys tree and returns an FS rooted at it, so every parser is tested against the
// exact text a real host produces (docs/TESTING.md §2).
func fixture(t *testing.T, files map[string]string) FS {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return FS{Root: root}
}

func byKey(samples []Sample) map[string]float64 {
	out := make(map[string]float64, len(samples))
	for _, s := range samples {
		out[s.Key] = s.V
	}
	return out
}

func closeTo(got, want float64) bool {
	d := math.Abs(got - want)
	return d < 1e-6 || d/math.Max(math.Abs(want), 1) < 1e-9
}

// /proc/stat of a two-thread, one-socket host, twice: the second read is a second later with half the ticks idle.
const statA = `cpu  20 0 10 170 0 0 0 0 0 0
cpu0 10 0 5 85 0 0 0 0 0 0
cpu1 10 0 5 85 0 0 0 0 0 0
intr 0
ctxt 0
`

const statB = `cpu  40 0 20 240 0 0 0 0 0 0
cpu0 15 0 5 80 0 0 0 0 0 0
cpu1 25 0 15 160 0 0 0 0 0 0
`

func TestParseProcStatSkipsAggregateAndGarbage(t *testing.T) {
	m := parseProcStat(statA + "cpu2 1 2\nnot a cpu\ncpuX 1 2 3 4 5\n")
	if len(m) != 2 {
		t.Fatalf("want 2 logical CPUs, got %d: %#v", len(m), m)
	}
	// total = user+nice+system+idle+iowait+irq+softirq+steal; idle counts idle+iowait.
	if got := m[0]; got.total != 100 || got.idle != 85 {
		t.Fatalf("cpu0 = %+v, want total 100 idle 85", got)
	}
	if _, ok := m[2]; ok {
		t.Fatal("a line with five fields only (no idle) must be ignored")
	}
}

func TestUtilBetween(t *testing.T) {
	if _, ok := utilBetween(cpuTimes{total: 10}, cpuTimes{total: 10}); ok {
		t.Fatal("a counter that did not move has no utilisation")
	}
	// 40 new ticks, 30 of them idle → 25 %.
	if u, ok := utilBetween(cpuTimes{idle: 40, total: 50}, cpuTimes{idle: 70, total: 90}); !ok || !closeTo(u, 25) {
		t.Fatalf("want 25 %%, got %v (ok=%v)", u, ok)
	}
	// A counter reset (idle went backwards while the total grew) reports 0 %, never a negative or a huge value.
	if u, ok := utilBetween(cpuTimes{idle: 10, total: 20}, cpuTimes{idle: 0, total: 30}); !ok || u != 0 {
		t.Fatalf("a reset must clamp to 0, got %v", u)
	}
	if u, ok := utilBetween(cpuTimes{idle: 0, total: 10}, cpuTimes{idle: 20, total: 20}); !ok || u != 0 {
		t.Fatalf("an idle-only delta must clamp to 0, got %v", u)
	}
}

const cpuinfoX86 = `processor	: 0
model name	: Intel(R) Xeon(R) Silver 4314 CPU @ 2.40GHz
physical id	: 0
core id		: 0

processor	: 1
model name	: Intel(R) Xeon(R) Silver 4314 CPU @ 2.40GHz
physical id	: 1
core id		: 0

`

const cpuinfoArm = `processor	: 0
BogoMIPS	: 48.00
Features	: fp asimd evtstrm

Hardware	: Raspberry Pi 4 Model B
`

func TestParseCPUInfo(t *testing.T) {
	x86 := parseCPUInfo(cpuinfoX86)
	if len(x86) != 2 || x86[0] == "" || x86[1] == "" {
		t.Fatalf("want one model name per socket, got %#v", x86)
	}
	arm := parseCPUInfo(cpuinfoArm)
	if arm[0] != "Raspberry Pi 4 Model B" {
		t.Fatalf("ARM falls back to Hardware, got %#v", arm)
	}
	if got := parseCPUInfo(""); len(got) != 0 {
		t.Fatalf("an empty file has no model, got %#v", got)
	}
}

const cpuTreeStat = `cpu0 10 0 5 85 0 0 0 0 0 0
cpu1 10 0 5 85 0 0 0 0 0 0
`

// cpu0: 30 more ticks, 20 of them idle → 33.3 %. cpu1: 40 more ticks, all idle → 0 %.
const cpuTreeStatB = `cpu0 20 0 5 105 0 0 0 0 0 0
cpu1 10 0 5 125 0 0 0 0 0 0
`

func cpuFS(t *testing.T) FS {
	files := map[string]string{
		"/proc/stat":    cpuTreeStat,
		"/proc/cpuinfo": cpuinfoX86,
		"/sys/devices/system/cpu/cpu0/topology/physical_package_id": "0",
		"/sys/devices/system/cpu/cpu0/topology/core_id":             "0",
		"/sys/devices/system/cpu/cpu1/topology/physical_package_id": "0",
		"/sys/devices/system/cpu/cpu1/topology/core_id":             "1",
		"/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq":     "2400000",
		"/sys/devices/system/cpu/cpu1/cpufreq/scaling_cur_freq":     "2400000",
		"/sys/class/hwmon/hwmon0/name":                              "coretemp",
		"/sys/class/hwmon/hwmon0/temp1_label":                       "Package id 0",
		"/sys/class/hwmon/hwmon0/temp1_input":                       "45000",
	}
	return fixture(t, files)
}

func TestCPUDevicesAndSample(t *testing.T) {
	fs := cpuFS(t)
	c := NewCPU(fs)
	devs := c.Devices(context.Background())
	if len(devs) != 1 || devs[0].ID != "0" || devs[0].Label == "" {
		t.Fatalf("want one package, got %#v", devs)
	}
	ctx := context.Background()
	if got, err := c.Sample(ctx, time.Now()); err != nil || got != nil {
		t.Fatalf("the first sample only primes the counters, got %v %v", got, err)
	}
	// cpu0 moves 40 ticks (10 → 15 user, 80 idle): 5 busy of 10 → 50 %; cpu1 moves 40 all idle → 0 %.
	fs2 := fs
	fs2.Root = fs.Root
	if err := os.WriteFile(filepath.Join(fs2.Root, "/proc/stat"), []byte(cpuTreeStatB), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := c.Sample(ctx, time.Now())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	if !closeTo(s["cpu.0.util"], 16.6666666667) {
		t.Fatalf("package use = %v, want 16.67 (mean of 33.3 and 0)", s["cpu.0.util"])
	}
	if !closeTo(s["cpu.0.freq"], 2.4e9) {
		t.Fatalf("frequency = %v", s["cpu.0.freq"])
	}
	if !closeTo(s["cpu.0.temp"], 45) {
		t.Fatalf("package temperature = %v", s["cpu.0.temp"])
	}
	if _, ok := s["cpu.core.0.util"]; !ok {
		t.Fatalf("per-thread series missing: %#v", s)
	}
}

func TestCPUSampleErrors(t *testing.T) {
	c := NewCPU(fixture(t, map[string]string{"/proc/stat": "cpu 1 2 3 4\n"}))
	if _, err := c.Sample(context.Background(), time.Now()); err == nil {
		t.Fatal("a /proc/stat with no per-CPU line must fail")
	}
	if _, err := NewCPU(fixture(t, map[string]string{})).Sample(context.Background(), time.Now()); err == nil {
		t.Fatal("a missing /proc/stat must fail")
	}
}

const meminfo = `MemTotal:       16384000 kB
MemFree:         2048000 kB
Buffers:          512000 kB
Cached:          4096000 kB
SReclaimable:     256000 kB
Shmem:            128000 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
`

func TestParseMeminfoAndARC(t *testing.T) {
	m := parseMeminfo(meminfo + "Badline\nHugePages_Total: 0\n")
	if m["MemTotal"] != 16384000*1024 {
		t.Fatalf("MemTotal in bytes = %d", m["MemTotal"])
	}
	if _, ok := m["Badline"]; ok {
		t.Fatal("a line without a colon must be ignored")
	}
	arc, ok := parseARC("13 1 0x01 1897 5 12345\nsize 4 19327352832\n")
	if !ok || arc != 19327352832 {
		t.Fatalf("ARC size = %d (ok=%v)", arc, ok)
	}
	if _, ok := parseARC(""); ok {
		t.Fatal("an empty arcstats has no ARC size")
	}
}

func TestMemorySampleWithAndWithoutARC(t *testing.T) {
	plain := NewMemory(fixture(t, map[string]string{"/proc/meminfo": meminfo}))
	got, err := plain.Sample(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	if _, ok := s["mem.arc"]; ok {
		t.Fatal("no arcstats file means no ARC series")
	}
	// cache = Buffers + Cached + SReclaimable - Shmem = 4 736 000 kB.
	if !closeTo(s["mem.cache"], 4736000*1024) {
		t.Fatalf("cache = %v", s["mem.cache"])
	}
	// used = total - free - cache = 9 600 000 kB.
	if !closeTo(s["mem.used"], 9600000*1024) {
		t.Fatalf("used = %v", s["mem.used"])
	}
	if !closeTo(s["mem.swap.used"], 1048576*1024) {
		t.Fatalf("swap used = %v", s["mem.swap.used"])
	}

	withARC := NewMemory(fixture(t, map[string]string{
		"/proc/meminfo":                meminfo,
		"/proc/spl/kstat/zfs/arcstats": "size 4 1073741824\n",
	}))
	got, err = withARC.Sample(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s = byKey(got)
	if !closeTo(s["mem.arc"], 1073741824) {
		t.Fatalf("ARC = %v", s["mem.arc"])
	}
	if !closeTo(s["mem.used"], 9600000*1024-1073741824) {
		t.Fatalf("used must leave the ARC out, got %v", s["mem.used"])
	}

	empty := NewMemory(fixture(t, map[string]string{"/proc/meminfo": "MemFree: 1 kB\n"}))
	if _, err := empty.Sample(context.Background(), time.Now()); err == nil {
		t.Fatal("a meminfo without MemTotal must fail")
	}
}

func TestSystemSample(t *testing.T) {
	sys := NewSystem(fixture(t, map[string]string{
		"/proc/loadavg": "1.50 0.75 0.25 2/345 6789\n",
		"/proc/uptime":  "86400.50 12345.00\n",
	}))
	got, err := sys.Sample(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	if s["sys.load1"] != 1.5 || s["sys.load5"] != 0.75 || s["sys.load15"] != 0.25 || s["sys.uptime"] != 86400.5 {
		t.Fatalf("load/uptime = %#v", s)
	}
	if _, err := NewSystem(fixture(t, map[string]string{"/proc/loadavg": "1.0\n"})).Sample(context.Background(), time.Now()); err == nil {
		t.Fatal("a malformed loadavg must fail")
	}
	if _, err := NewSystem(fixture(t, map[string]string{})).Sample(context.Background(), time.Now()); err == nil {
		t.Fatal("a missing loadavg must fail")
	}
}

const netdev = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
  eth0: 2048 20 1 2 0 0 0 0 1024 5 3 4 0 0 0 0
 docker0: 10 1 0 0 0 0 0 0 10 1 0 0 0 0 0 0
 short: 1 2 3
`

func TestParseNetDev(t *testing.T) {
	m := parseNetDev(netdev)
	if len(m) != 3 {
		t.Fatalf("want 3 interfaces with 16 counters, got %d", len(m))
	}
	if got := m["eth0"]; got.rx != 2048 || got.tx != 1024 || got.errs != 4 || got.drops != 6 {
		t.Fatalf("eth0 = %+v", got)
	}
	if !isVirtualIface("docker0") || !isVirtualIface("lo") || !isVirtualIface("veth123") || isVirtualIface("eth0") {
		t.Fatal("virtual interface detection is wrong")
	}
}

func TestNetworkDevicesAndRates(t *testing.T) {
	fs := fixture(t, map[string]string{
		"/proc/net/dev":                    netdev,
		"/sys/class/net/eth0/operstate":    "up",
		"/sys/class/net/eth0/speed":        "10000",
		"/sys/class/net/lo/operstate":      "unknown",
		"/sys/class/net/docker0/operstate": "down",
	})
	n := NewNetwork(fs)
	devs := n.Devices(context.Background())
	if len(devs) != 3 || devs[0].ID != "docker0" {
		t.Fatalf("devices must be sorted by id, got %#v", devs)
	}
	ctx := context.Background()
	t0 := time.Unix(1000, 0)
	if got, err := n.Sample(ctx, t0); err != nil || got != nil {
		t.Fatalf("the first round primes the counters, got %v %v", got, err)
	}
	// 1024 more bytes on eth0 in 2 s = 512 B/s; a counter that goes backwards reports 0, not a negative rate.
	if err := os.WriteFile(filepath.Join(fs.Root, "/proc/net/dev"), []byte(strings.Replace(netdev, "eth0: 2048", "eth0: 3072", 1)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := n.Sample(ctx, t0.Add(2*time.Second))
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	if !closeTo(s["net.eth0.rx"], 512) {
		t.Fatalf("rx rate = %v, want 512 B/s", s["net.eth0.rx"])
	}
	if !closeTo(s["net.eth0.speed"], 1e10) {
		t.Fatalf("link speed = %v", s["net.eth0.speed"])
	}
	if !closeTo(s["net.eth0.errors"], 10) {
		t.Fatalf("errors and drops = %v, want 10", s["net.eth0.errors"])
	}
	if !closeTo(s["net.lo.rx"], 0) {
		t.Fatalf("an unchanged counter is 0 B/s, got %v", s["net.lo.rx"])
	}
}

const diskstats = `   8       0 sda 100 0 2000 40 50 0 1000 20 0 300 60 0 0 0 0
   8      16 sdb 10 0 20 4 5 0 10 2 0 30 6 0 0 0 0
   7       0 loop0 1 0 1 1 1 0 1 1 0 1 1 0 0 0 0
   7       1 loop1 short
`

func diskFS(t *testing.T) FS {
	return fixture(t, map[string]string{
		"/proc/diskstats":                          diskstats,
		"/sys/block/sda/device/model":              "WDC WD140EFGX-68B",
		"/sys/block/sda/queue/rotational":          "1",
		"/sys/block/sda/size":                      "27344764928",
		"/sys/block/sdb/queue/rotational":          "0",
		"/sys/block/loop0/queue/rotational":        "1",
		"/sys/class/hwmon/hwmon1/name":             "drivetemp",
		"/sys/class/hwmon/hwmon1/temp1_input":      "34000",
		"/sys/class/hwmon/hwmon1/device/block/sda": "",
	})
}

func TestParseDiskstatsAndSkipBlock(t *testing.T) {
	m := parseDiskstats(diskstats)
	if len(m) != 3 {
		t.Fatalf("want 3 devices with 13+ fields, got %d", len(m))
	}
	if got := m["sda"]; got.reads != 100 || got.readSectors != 2000 || got.writes != 50 || got.writeSectors != 1000 || got.ioMs != 300 {
		t.Fatalf("sda = %+v", got)
	}
	for _, n := range []string{"loop0", "zram0", "dm-0", "sr0", "nvme0n1"} {
		if got, want := skipBlock(n), n != "nvme0n1"; got != want {
			t.Fatalf("skipBlock(%q) = %v, want %v", n, got, want)
		}
	}
}

func TestDisksDevicesAndSample(t *testing.T) {
	fs := diskFS(t)
	d := NewDisks(fs)
	devs := d.Devices(context.Background())
	if len(devs) != 2 || devs[0].ID != "sda" || devs[0].Label != "WDC WD140EFGX-68B" {
		t.Fatalf("want sda and sdb only, got %#v", devs)
	}
	if devs[0].Props["type"] != "hdd" || devs[1].Props["type"] != "ssd" {
		t.Fatalf("rotational flag decides hdd/ssd, got %#v", devs)
	}
	ctx := context.Background()
	t0 := time.Unix(2000, 0)
	if got, err := d.Sample(ctx, t0); err != nil || got != nil {
		t.Fatalf("the first round primes the counters, got %v %v", got, err)
	}
	next := strings.Replace(diskstats, "   8       0 sda 100 0 2000 40 50 0 1000 20 0 300 60", "   8       0 sda 140 0 4000 40 70 0 1400 20 0 800 60", 1)
	if err := os.WriteFile(filepath.Join(fs.Root, "/proc/diskstats"), []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := d.Sample(ctx, t0.Add(2*time.Second))
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	// 2000 more sectors of 512 B in 2 s = 512 000 B/s; 40 + 20 operations = 30 IOPS; 500 ms busy of 2000 = 25 %.
	if !closeTo(s["disk.sda.read"], 512000) {
		t.Fatalf("read = %v", s["disk.sda.read"])
	}
	if !closeTo(s["disk.sda.iops"], 30) {
		t.Fatalf("iops = %v", s["disk.sda.iops"])
	}
	if !closeTo(s["disk.sda.util"], 25) {
		t.Fatalf("busy = %v", s["disk.sda.util"])
	}
	if !closeTo(s["disk.sda.temp"], 34) {
		t.Fatalf("temperature from drivetemp = %v", s["disk.sda.temp"])
	}
	if _, ok := s["disk.sdb.read"]; !ok {
		t.Fatal("a device with unchanged counters still reports a 0 rate")
	}
}

func TestNumAndNvidiaLine(t *testing.T) {
	for in, want := range map[string]float64{"45": 45, " 3.5 ": 3.5, "[N/A]": math.NaN(), "": math.NaN()} {
		got := num(in)
		if want != want { // NaN
			if got == got {
				t.Fatalf("num(%q) = %v, want NaN", in, got)
			}
			continue
		}
		if got != want {
			t.Fatalf("num(%q) = %v, want %v", in, got, want)
		}
	}

	line := "0, NVIDIA GeForce RTX 3090, 55, 61, 2048, 24576, 120.50, 350.00, 45\n"
	r, err := parseNvidiaLine(line)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if r.idx != 0 || r.name != "NVIDIA GeForce RTX 3090" || r.util != 55 || r.memT != 24576 || r.limit != 350 || r.fan != 45 {
		t.Fatalf("reading = %+v", r)
	}
	if _, err := parseNvidiaLine("0, GPU, 1, 2, 3"); err == nil {
		t.Fatal("a line with 5 fields must fail")
	}
	if _, err := parseNvidiaLine("x, GPU, 1, 2, 3, 4, 5, 6, 7"); err == nil {
		t.Fatal("a non-numeric index must fail")
	}
	na, err := parseNvidiaLine("1, GPU, [N/A], [Not Supported], 0, 0, [N/A], 0, 0")
	if err != nil {
		t.Fatalf("unsupported fields are NaN, not an error: %v", err)
	}
	if !math.IsNaN(na.util) || !math.IsNaN(na.temp) || !math.IsNaN(na.power) {
		t.Fatalf("unsupported values must be NaN, got %+v", na)
	}
}

type fakeCaller struct {
	zones []RAPLZone
	err   error
}

func (f *fakeCaller) Call(_ context.Context, _ string, _ priv.Meta, _, result any) error {
	if f.err != nil {
		return f.err
	}
	// The helper answers JSON, so the fake goes through the same encoding: the caller sees the tags it expects.
	b, err := json.Marshal(map[string]any{"zones": f.zones})
	if err != nil {
		return err
	}
	return json.Unmarshal(b, result)
}

func TestRAPLSample(t *testing.T) {
	call := &fakeCaller{zones: []RAPLZone{{Name: "package-0", EnergyUJ: 10_000_000, MaxUJ: 262143328850}}}
	r := NewRAPL(call)
	ctx := context.Background()
	t0 := time.Unix(3000, 0)
	if got, err := r.Sample(ctx, t0); err != nil || got != nil {
		t.Fatalf("the first round primes the counter, got %v %v", got, err)
	}
	call.zones = []RAPLZone{
		{Name: "package-0", EnergyUJ: 12_000_000, MaxUJ: 262143328850},
		{Name: "package-1", EnergyUJ: 5_000_000, MaxUJ: 262143328850},
		{Name: "dram", EnergyUJ: 1_000_000, MaxUJ: 0},
	}
	got, err := r.Sample(ctx, t0.Add(2*time.Second))
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	s := byKey(got)
	// 2 J over 2 s = 1 W; a zone without a previous reading is skipped, as is a non-package zone.
	if !closeTo(s["cpu.0.power"], 1) {
		t.Fatalf("package power = %v, want 1 W", s["cpu.0.power"])
	}
	if _, ok := s["cpu.1.power"]; ok {
		t.Fatal("a package seen for the first time has no rate yet")
	}

	// A wrapped counter (max 10 J) gives max-prev+cur = 9 J over 1 s = 9 W.
	wrapped := &fakeCaller{zones: []RAPLZone{{Name: "package-0", EnergyUJ: 9_000_000, MaxUJ: 10_000_000}}}
	w := NewRAPL(wrapped)
	if _, err := w.Sample(ctx, t0); err != nil {
		t.Fatal(err)
	}
	wrapped.zones = []RAPLZone{{Name: "package-0", EnergyUJ: 2_000_000, MaxUJ: 10_000_000}}
	got, err = w.Sample(ctx, t0.Add(time.Second))
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	if !closeTo(byKey(got)["cpu.0.power"], 3) {
		t.Fatalf("wrap = 10-9+2 = 3 J/s, got %v", byKey(got)["cpu.0.power"])
	}

	// No helper: RAPL is unavailable, with a reason the dashboard can print.
	if _, err := NewRAPL(&fakeCaller{err: errors.New("helper unavailable")}).Sample(ctx, t0); err == nil ||
		!strings.Contains(err.Error(), "privileged helper") {
		t.Fatalf("want a helper error, got %v", err)
	}
}
