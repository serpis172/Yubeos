//go:build linux

package privd

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/pty"
)

// Virtual Machines (docs/modules/vms.md): the helper owns the libvirt connection, the disk directory and the ISO
// directory. yubeosd can only name one of the methods below; no command line ever crosses the socket.
const (
	vmURI     = "qemu:///system"
	vmNetwork = "default"
)

// The two directories are variables so a test can point them at a scratch directory; the helper uses the fixed paths.
var (
	vmDiskDir = "/var/lib/yubeos/vms"
	vmISODir  = "/var/lib/yubeos/isos"
)

const (
	gpuNone   = "none"
	gpuVirtio = "virtio"
	gpuVirgl  = "virgl"
)

var vmNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$`)

type vmDisk struct {
	Target  string  `json:"target"`
	Path    string  `json:"path"`
	SizeGiB float64 `json:"sizeGiB"`
	UsedGiB float64 `json:"usedGiB"`
}

type vmStats struct {
	CPUPct     float64 `json:"cpuPct"`
	MemUsedMiB int     `json:"memUsedMiB"`
}

type vmInfo struct {
	Name      string   `json:"name"`
	State     string   `json:"state"`
	OS        string   `json:"os,omitempty"`
	VCPUs     int      `json:"vcpus"`
	MemoryMiB int      `json:"memoryMiB"`
	DiskGiB   float64  `json:"diskGiB"`
	DiskPath  string   `json:"diskPath,omitempty"`
	Disks     []vmDisk `json:"disks"`
	ISO       string   `json:"iso,omitempty"`
	GPU       string   `json:"gpu"`
	Autostart bool     `json:"autostart"`
	Stats     vmStats  `json:"stats"`
}

type vmISO struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
}

type vmHost struct {
	Available bool    `json:"available"`
	Reason    string  `json:"reason,omitempty"`
	Version   string  `json:"version,omitempty"`
	DiskDir   string  `json:"diskDir,omitempty"`
	ISODir    string  `json:"isoDir,omitempty"`
	Network   string  `json:"network,omitempty"`
	ISOs      []vmISO `json:"isos"`
}

type vmCreateInput struct {
	Name         string `json:"name"`
	OS           string `json:"os"`
	VCPUs        int    `json:"vcpus"`
	MemoryMiB    int    `json:"memoryMiB"`
	DiskGiB      int    `json:"diskGiB"`
	ExtraDiskGiB []int  `json:"extraDiskGiB"`
	GPU          string `json:"gpu"`
	ISO          string `json:"iso"`
	Start        bool   `json:"start"`
}

type vmActionInput struct {
	Name   string `json:"name"`
	Action string `json:"action"`
}

type vmDeleteInput struct {
	Name string `json:"name"`
}

type vmConsoleInput struct {
	Name string `json:"name"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// domainXML is the subset of the libvirt domain XML the list reads back.
type domainXML struct {
	Name        string `xml:"name"`
	UUID        string `xml:"uuid"`
	Title       string `xml:"title"`
	Description string `xml:"description"`
	VCPU        int    `xml:"vcpu"`
	Memory      struct {
		Unit  string `xml:"unit,attr"`
		Value int64  `xml:",chardata"`
	} `xml:"memory"`
	Devices struct {
		Disks []struct {
			Device string `xml:"device,attr"`
			Source struct {
				File string `xml:"file,attr"`
			} `xml:"source"`
			Target struct {
				Dev string `xml:"dev,attr"`
			} `xml:"target"`
		} `xml:"disk"`
		Videos []struct {
			Model struct {
				Type         string `xml:"type,attr"`
				Acceleration *struct {
					Accel3D string `xml:"accel3d,attr"`
				} `xml:"acceleration"`
			} `xml:"model"`
		} `xml:"video"`
	} `xml:"devices"`
}

// RegisterVMs adds the vm.* methods (read: host/list, mutate: create/action/console, destructive: delete).
func RegisterVMs(s *Server) {
	s.Register(Method{Name: "vm.host", Class: Read, Handle: vmHostInfo})
	s.Register(Method{Name: "vm.list", Class: Read, Handle: vmList})
	s.Register(Method{Name: "vm.create", Class: Mutate, Handle: vmCreate})
	s.Register(Method{Name: "vm.action", Class: Mutate, Handle: vmAction})
	s.Register(Method{Name: "vm.delete", Class: Destructive, Handle: vmDelete})
	s.Register(Method{Name: "vm.console", Class: Mutate, Handle: vmConsoleOpen})
	s.Register(Method{Name: "vm.console.resize", Class: Mutate, Handle: vmConsoleResize})
	s.Register(Method{Name: "vm.console.kill", Class: Mutate, Handle: vmConsoleKill})
}

func virsh(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "virsh", append([]string{"-c", vmURI}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func vmHostInfo(ctx context.Context, _ priv.Meta, _ json.RawMessage) (any, error) {
	h := vmHost{Available: false, DiskDir: vmDiskDir, ISODir: vmISODir, Network: vmNetwork, ISOs: []vmISO{}}
	if _, err := exec.LookPath("virsh"); err != nil {
		h.Reason = "virsh is not installed (libvirt-client)"
		return h, nil
	}
	version, verr := virsh(ctx, "version")
	if verr != nil {
		h.Reason = "libvirt is not reachable: " + tail(version)
		return h, nil
	}
	h.Version = hypervisorVersion(version)
	if out, err := virsh(ctx, "list", "--all", "--name"); err != nil {
		h.Reason = "the libvirt daemon is not reachable: " + tail(out)
		return h, nil
	}
	h.ISOs = listVMSISOs()
	h.Available = true
	return h, nil
}

func vmList(ctx context.Context, _ priv.Meta, _ json.RawMessage) (any, error) {
	names, err := vmNames(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]vmInfo, 0, len(names))
	for _, name := range names {
		info, err := inspectVM(ctx, name)
		if err != nil {
			return nil, err
		}
		items = append(items, info)
	}
	return struct {
		Items []vmInfo `json:"items"`
	}{items}, nil
}

func vmCreate(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[vmCreateInput](raw)
	if err != nil {
		return nil, err
	}
	if !vmNameRE.MatchString(in.Name) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid virtual machine name")
	}
	if in.VCPUs < 1 || in.VCPUs > 32 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "vcpus must be between 1 and 32")
	}
	if in.MemoryMiB < 256 || in.MemoryMiB > 262144 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "memoryMiB must be between 256 and 262144")
	}
	if in.DiskGiB < 1 || in.DiskGiB > 4096 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "diskGiB must be between 1 and 4096")
	}
	if len(in.ExtraDiskGiB) > 3 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "at most 3 additional disks")
	}
	for _, size := range in.ExtraDiskGiB {
		if size < 1 || size > 4096 {
			return nil, priv.Errorf(priv.CodeInvalidParams, "every additional disk must be between 1 and 4096 GiB")
		}
	}
	switch in.GPU {
	case "", gpuVirtio:
		in.GPU = gpuVirtio
	case gpuNone, gpuVirgl:
	default:
		return nil, priv.Errorf(priv.CodeInvalidParams, "gpu must be none, virtio or virgl")
	}
	if len(in.OS) > 60 || strings.ContainsFunc(in.OS, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "os must be at most 60 printable characters")
	}
	for _, bin := range []string{"virsh", "qemu-img"} {
		if _, err := exec.LookPath(bin); err != nil {
			return nil, priv.Errorf(priv.CodeUnavailable, "%s is not installed", bin)
		}
	}
	if err := os.MkdirAll(vmDiskDir, 0o750); err != nil {
		return nil, fmt.Errorf("vms: create %s: %w", vmDiskDir, err)
	}
	if err := os.MkdirAll(vmISODir, 0o750); err != nil {
		return nil, fmt.Errorf("vms: create %s: %w", vmISODir, err)
	}

	names, err := vmNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if name == in.Name {
			return nil, priv.Errorf(priv.CodeInvalidParams, "a virtual machine named %s already exists", in.Name)
		}
	}

	isoPath := ""
	if in.ISO != "" {
		if filepath.Base(in.ISO) != in.ISO || strings.HasPrefix(in.ISO, ".") || !strings.HasSuffix(strings.ToLower(in.ISO), ".iso") {
			return nil, priv.Errorf(priv.CodeInvalidParams, "iso must be the file name of an .iso image")
		}
		isoPath = filepath.Join(vmISODir, in.ISO)
		if fi, err := os.Stat(isoPath); err != nil || !fi.Mode().IsRegular() {
			return nil, priv.Errorf(priv.CodeInvalidParams, "ISO image %s is not in %s", in.ISO, vmISODir)
		}
	}

	sizes := append([]int{in.DiskGiB}, in.ExtraDiskGiB...)
	paths := make([]string, 0, len(sizes))
	cleanup := func() {
		for _, path := range paths {
			_ = os.Remove(path)
		}
	}
	for i, size := range sizes {
		// A dot is not allowed in a domain name, so <name>.dataN.qcow2 can never collide with the primary disk
		// of another machine (which is always <other>.qcow2).
		path := filepath.Join(vmDiskDir, in.Name+".qcow2")
		if i > 0 {
			path = filepath.Join(vmDiskDir, fmt.Sprintf("%s.data%d.qcow2", in.Name, i))
		}
		if _, err := os.Lstat(path); err == nil {
			return nil, priv.Errorf(priv.CodeInvalidParams, "a disk named %s already exists; remove it or choose another name", filepath.Base(path))
		}
		if out, err := qemuImg(ctx, "create", "-f", "qcow2", "-o", "preallocation=metadata", path, strconv.Itoa(size)+"G"); err != nil {
			cleanup()
			return nil, priv.Errorf(priv.CodeUnavailable, "cannot create the disk %s: %s", filepath.Base(path), tail(out))
		}
		paths = append(paths, path)
	}

	xmlPath := filepath.Join(vmDiskDir, "."+in.Name+".xml")
	if err := os.WriteFile(xmlPath, []byte(domainDocument(in, paths, isoPath)), 0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("vms: write domain XML: %w", err)
	}
	out, err := virsh(ctx, "define", xmlPath)
	_ = os.Remove(xmlPath)
	if err != nil {
		cleanup()
		return nil, priv.Errorf(priv.CodeUnavailable, "cannot define the domain: %s", tail(out))
	}
	if in.Start {
		if out, err := virsh(ctx, "start", in.Name); err != nil {
			_, _ = virsh(ctx, "undefine", in.Name)
			cleanup()
			return nil, priv.Errorf(priv.CodeUnavailable, "cannot start the domain: %s", tail(out))
		}
	}
	return inspectVM(ctx, in.Name)
}

func vmAction(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[vmActionInput](raw)
	if err != nil {
		return nil, err
	}
	if !vmNameRE.MatchString(in.Name) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid virtual machine name")
	}
	var command string
	switch in.Action {
	case "start":
		command = "start"
	case "shutdown":
		command = "shutdown"
	case "stop":
		command = "destroy"
	case "reboot":
		command = "reboot"
	default:
		return nil, priv.Errorf(priv.CodeInvalidParams, "action must be start, shutdown, stop or reboot")
	}
	state, err := virsh(ctx, "domstate", in.Name)
	if err != nil {
		return nil, priv.Errorf(priv.CodeNotFound, "virtual machine %s not found", in.Name)
	}
	running := normalizeVMState(state) == "running"
	if in.Action == "start" && running {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%s is already running", in.Name)
	}
	if in.Action != "start" && !running {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%s is not running", in.Name)
	}
	if out, err := virsh(ctx, command, in.Name); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "%s %s failed: %s", command, in.Name, tail(out))
	}
	return map[string]string{"name": in.Name, "action": in.Action}, nil
}

func vmDelete(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[vmDeleteInput](raw)
	if err != nil {
		return nil, err
	}
	if !vmNameRE.MatchString(in.Name) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid virtual machine name")
	}
	names, err := vmNames(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, name := range names {
		if name == in.Name {
			found = true
			break
		}
	}
	if !found {
		return nil, priv.Errorf(priv.CodeNotFound, "virtual machine %s not found", in.Name)
	}
	if state, err := virsh(ctx, "domstate", in.Name); err == nil && normalizeVMState(state) == "running" {
		_, _ = virsh(ctx, "destroy", in.Name) // stop it first; undefine refuses a running domain
	}
	if out, err := virsh(ctx, "undefine", in.Name); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "cannot undefine the domain: %s", tail(out))
	}
	// Remove only files this module can have created for that domain.
	primary := filepath.Join(vmDiskDir, in.Name+".qcow2")
	if err := os.Remove(primary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, priv.Errorf(priv.CodeUnavailable, "the domain was removed but its disk could not be deleted: %v", err)
	}
	if extra, err := filepath.Glob(filepath.Join(vmDiskDir, in.Name+".data[0-9].qcow2")); err == nil {
		for _, path := range extra {
			_ = os.Remove(path)
		}
	}
	_ = os.Remove(filepath.Join(vmDiskDir, "."+in.Name+".xml"))
	return nil, nil
}

// ---- serial console -------------------------------------------------------------------------------------------

type vmConsoleResult struct {
	ID  string `json:"id"`
	Pid int    `json:"pid"`

	fd *os.File
}

// TakeFD hands the master descriptor to the response (SCM_RIGHTS); the JSON carries only id/pid.
func (r *vmConsoleResult) TakeFD() *os.File {
	f := r.fd
	r.fd = nil
	return f
}

var vmConsoles = struct {
	mu sync.Mutex
	m  map[string]*pty.Session
}{m: map[string]*pty.Session{}}

func vmConsoleOpen(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[vmConsoleInput](raw)
	if err != nil {
		return nil, err
	}
	if !vmNameRE.MatchString(in.Name) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid virtual machine name")
	}
	if in.Cols == 0 || in.Rows == 0 || in.Cols > 1000 || in.Rows > 1000 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "cols and rows must be 1..1000")
	}
	virshPath, err := exec.LookPath("virsh")
	if err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "virsh is not installed")
	}
	state, err := virsh(ctx, "domstate", in.Name)
	if err != nil {
		return nil, priv.Errorf(priv.CodeNotFound, "virtual machine %s not found", in.Name)
	}
	if normalizeVMState(state) != "running" {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%s is not running: start it before opening the console", in.Name)
	}
	sess, err := pty.Spawn(pty.Request{
		Shell: virshPath, Args: []string{"-c", vmURI, "console", in.Name, "--force"},
		Env: []string{
			"TERM=xterm-256color", "LANG=C.UTF-8",
			"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		},
		Dir: "/", Cols: in.Cols, Rows: in.Rows, UID: -1, GID: -1, ChownSlave: -1,
	})
	if err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "cannot open the serial console: %v", err)
	}
	dup, err := syscall.Dup(int(sess.Master.Fd()))
	if err != nil {
		sess.Terminate(time.Second)
		_ = sess.Close()
		return nil, priv.Errorf(priv.CodeInternal, "cannot duplicate the console descriptor")
	}
	id := randomID()
	vmConsoles.mu.Lock()
	vmConsoles.m[id] = sess
	vmConsoles.mu.Unlock()
	go func() {
		_ = sess.Wait()
		vmConsoles.mu.Lock()
		delete(vmConsoles.m, id)
		vmConsoles.mu.Unlock()
		_ = sess.Close()
	}()
	return &vmConsoleResult{ID: id, Pid: sess.Pid(), fd: os.NewFile(uintptr(dup), "vm-console")}, nil
}

func vmConsoleResize(_ context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	var in struct {
		ID   string `json:"id"`
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid request")
	}
	if in.Cols == 0 || in.Rows == 0 || in.Cols > 1000 || in.Rows > 1000 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "cols and rows must be 1..1000")
	}
	vmConsoles.mu.Lock()
	sess := vmConsoles.m[in.ID]
	vmConsoles.mu.Unlock()
	if sess == nil {
		return nil, priv.Errorf(priv.CodeNotFound, "no such console session")
	}
	if err := sess.Resize(in.Cols, in.Rows); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot resize the console")
	}
	return nil, nil
}

func vmConsoleKill(_ context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid request")
	}
	vmConsoles.mu.Lock()
	sess := vmConsoles.m[in.ID]
	delete(vmConsoles.m, in.ID)
	vmConsoles.mu.Unlock()
	if sess == nil {
		return nil, nil // already gone: idempotent
	}
	sess.Terminate(2 * time.Second)
	_ = sess.Close()
	return nil, nil
}

// ---- helpers --------------------------------------------------------------------------------------------------

func qemuImg(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "qemu-img", args...).CombinedOutput()
	return string(out), err
}

func vmNames(ctx context.Context) ([]string, error) {
	out, err := virsh(ctx, "list", "--all", "--name")
	if err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "cannot list the domains: %s", tail(out))
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func inspectVM(ctx context.Context, name string) (vmInfo, error) {
	info := vmInfo{Name: name, GPU: gpuNone, Disks: []vmDisk{}}
	out, err := virsh(ctx, "dumpxml", name)
	if err != nil {
		return info, priv.Errorf(priv.CodeUnavailable, "cannot read %s: %s", name, tail(out))
	}
	var doc domainXML
	if err := xml.Unmarshal([]byte(out), &doc); err != nil {
		return info, priv.Errorf(priv.CodeInternal, "cannot parse the domain XML of %s", name)
	}
	info.VCPUs = doc.VCPU
	info.MemoryMiB = int(memoryMiB(doc.Memory.Value, doc.Memory.Unit))
	info.OS = strings.TrimSpace(doc.Title)
	if info.OS == "" {
		info.OS = strings.TrimSpace(doc.Description)
	}
	info.GPU = detectGPU(doc)
	for _, disk := range doc.Devices.Disks {
		if disk.Source.File == "" {
			continue
		}
		if disk.Device == "cdrom" {
			info.ISO = filepath.Base(disk.Source.File)
			continue
		}
		entry := vmDisk{Target: disk.Target.Dev, Path: disk.Source.File}
		if fi, statErr := os.Stat(disk.Source.File); statErr == nil {
			entry.SizeGiB = float64(fi.Size()) / (1 << 30)
		}
		info.Disks = append(info.Disks, entry)
	}
	if len(info.Disks) > 0 {
		info.DiskPath = info.Disks[0].Path
		info.DiskGiB = info.Disks[0].SizeGiB
	}
	if state, err := virsh(ctx, "domstate", name); err == nil {
		info.State = normalizeVMState(state)
	}
	if domInfo, err := virsh(ctx, "dominfo", name); err == nil {
		info.Autostart = autostartEnabled(domInfo)
	}
	allocation, cpuTime, rss := domStats(ctx, name)
	for i := range info.Disks {
		info.Disks[i].UsedGiB = float64(allocation[info.Disks[i].Path]) / (1 << 30)
	}
	if info.State == "running" {
		info.Stats = vmStats{CPUPct: cpuPercent(name, cpuTime), MemUsedMiB: int(rss / 1024)}
	}
	return info, nil
}

// domStats reads one domain's block allocation, cumulative CPU time and guest RSS in one call.
func domStats(ctx context.Context, name string) (allocation map[string]int64, cpuTime, rssKiB int64) {
	allocation = map[string]int64{}
	out, err := virsh(ctx, "domstats", name, "--state", "--cpu-total", "--balloon", "--block")
	if err != nil {
		return allocation, 0, 0
	}
	blockPath := map[string]string{}
	blockAlloc := map[string]int64{}
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch {
		case key == "cpu.time":
			cpuTime, _ = strconv.ParseInt(value, 10, 64)
		case key == "balloon.rss":
			rssKiB, _ = strconv.ParseInt(value, 10, 64)
		case strings.HasPrefix(key, "block."):
			parts := strings.SplitN(key, ".", 3)
			if len(parts) != 3 {
				continue
			}
			switch parts[2] {
			case "path":
				blockPath[parts[1]] = value
			case "allocation":
				blockAlloc[parts[1]], _ = strconv.ParseInt(value, 10, 64)
			}
		}
	}
	for idx, path := range blockPath {
		allocation[path] = blockAlloc[idx]
	}
	return allocation, cpuTime, rssKiB
}

type cpuSample struct {
	at time.Time
	ns int64
}

var cpuSamples = struct {
	sync.Mutex
	m map[string]cpuSample
}{m: map[string]cpuSample{}}

// cpuPercent derives the CPU usage from two domstats samples of the same domain.
func cpuPercent(name string, ns int64) float64 {
	now := time.Now()
	cpuSamples.Lock()
	defer cpuSamples.Unlock()
	prev, ok := cpuSamples.m[name]
	cpuSamples.m[name] = cpuSample{at: now, ns: ns}
	if !ok || ns <= 0 {
		return 0
	}
	elapsed := now.Sub(prev.at).Nanoseconds()
	if elapsed <= 0 || ns < prev.ns {
		return 0
	}
	pct := float64(ns-prev.ns) / float64(elapsed) * 100
	if pct < 0 {
		return 0
	}
	if pct > 3200 {
		return 3200
	}
	return pct
}

// domainDocument renders the domain Yubeos defines: virtio disks, optional SATA CD-ROM, default NAT network,
// the chosen video model and a VNC console bound to loopback. Values are escaped; all of them are validated.
func domainDocument(in vmCreateInput, diskPaths []string, isoPath string) string {
	boot := "<boot dev='hd'/>"
	cdrom := ""
	if isoPath != "" {
		boot = "<boot dev='cdrom'/><boot dev='hd'/>"
		cdrom = fmt.Sprintf(`
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='%s'/>
      <target dev='sda' bus='sata'/>
      <readonly/>
    </disk>`, xmlEscape(isoPath))
	}
	var disks strings.Builder
	for i, path := range diskPaths {
		fmt.Fprintf(&disks, `
    <disk type='file' device='disk'>
      <driver name='qemu' type='qcow2'/>
      <source file='%s'/>
      <target dev='vd%c' bus='virtio'/>
    </disk>`, xmlEscape(path), 'a'+rune(i))
	}
	video := ""
	switch in.GPU {
	case gpuNone:
	case gpuVirgl:
		video = "\n    <video><model type='virtio'><acceleration accel3d='yes'/></model></video>"
	default:
		video = "\n    <video><model type='virtio'/></video>"
	}
	title := ""
	if in.OS != "" {
		title = "\n  <title>" + xmlEscape(in.OS) + "</title>"
	}
	return fmt.Sprintf(`<domain type='kvm'>
  <name>%s</name>%s
  <memory unit='MiB'>%d</memory>
  <vcpu>%d</vcpu>
  <os>
    <type arch='x86_64'>hvm</type>
    %s
  </os>
  <features><acpi/><apic/></features>
  <devices>%s%s
    <interface type='network'>
      <source network='%s'/>
      <model type='virtio'/>
    </interface>
    <graphics type='vnc' port='-1' autoport='yes' listen='127.0.0.1'/>%s
    <console type='pty'/>
  </devices>
</domain>
`, xmlEscape(in.Name), title, in.MemoryMiB, in.VCPUs, boot, disks.String(), cdrom, xmlEscape(vmNetwork), video)
}

func detectGPU(doc domainXML) string {
	if len(doc.Devices.Videos) == 0 {
		return gpuNone
	}
	for _, video := range doc.Devices.Videos {
		if video.Model.Acceleration != nil && strings.EqualFold(video.Model.Acceleration.Accel3D, "yes") {
			return gpuVirgl
		}
	}
	return gpuVirtio
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func memoryMiB(value int64, unit string) int64 {
	switch strings.ToLower(unit) {
	case "gib", "gb":
		return value * 1024
	case "mib", "mb", "":
		return value
	case "kib", "kb":
		return value / 1024
	case "b":
		return value / (1024 * 1024)
	default:
		return value
	}
}

func normalizeVMState(out string) string {
	switch state := strings.TrimSpace(out); state {
	case "shut off", "":
		return "stopped"
	case "running", "paused", "crashed", "pmsuspended":
		if state == "pmsuspended" {
			return "paused"
		}
		return state
	default:
		return "unknown"
	}
}

func autostartEnabled(domInfo string) bool {
	for _, line := range strings.Split(domInfo, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Autostart:") {
			return strings.HasSuffix(strings.TrimSpace(line), "enable")
		}
	}
	return false
}

func hypervisorVersion(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "Running hypervisor:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Running hypervisor:"))
		}
	}
	return strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
}

func listVMSISOs() []vmISO {
	out := []vmISO{}
	entries, err := os.ReadDir(vmISODir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".iso") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, vmISO{Name: entry.Name(), SizeBytes: info.Size()})
	}
	return out
}
