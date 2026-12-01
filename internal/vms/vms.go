// Package vms is the Virtual Machines section: libvirt/QEMU domains controlled through the root helper
// (docs/modules/vms.md). The Service validates every request and talks to a Backend: Priv calls the helper's
// vm.* methods, Mock feeds --demo and the tests.
package vms

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Sentinel errors the HTTP layer maps to problem+json statuses.
var (
	ErrNotFound     = errors.New("virtual machine not found")
	ErrInvalid      = errors.New("invalid virtual machine request")
	ErrExists       = errors.New("a virtual machine with this name already exists")
	ErrUnavailable  = errors.New("the virtualization host is not available")
	ErrNotSupported = errors.New("operation not supported")
)

// Actions accepted by the API: ACPI shutdown, forced power-off and reboot. Start is handled as its own case.
const (
	ActionStart    = "start"
	ActionShutdown = "shutdown"
	ActionStop     = "stop"
	ActionReboot   = "reboot"
)

// GPU models the create form can request. There is no PCI passthrough: binding a host GPU to vfio-pci is a
// host-wide, reboot-prone operation that needs its own confirmation flow.
const (
	GPUNone   = "none"
	GPUVirtio = "virtio"
	GPUVirgl  = "virgl"
)

// Disk is one disk device of a domain.
type Disk struct {
	Target  string  `json:"target"`
	Path    string  `json:"path"`
	SizeGiB float64 `json:"sizeGiB"`
	UsedGiB float64 `json:"usedGiB"`
}

// Stats is the live utilisation of a running domain (zeroes when stopped).
type Stats struct {
	CPUPct     float64 `json:"cpuPct"`
	MemUsedMiB int     `json:"memUsedMiB"`
}

// VM is one domain. State is normalised to running/stopped/paused/crashed/unknown (libvirt says "shut off").
type VM struct {
	Name      string  `json:"name"`
	State     string  `json:"state"`
	OS        string  `json:"os,omitempty"`
	VCPUs     int     `json:"vcpus"`
	MemoryMiB int     `json:"memoryMiB"`
	DiskGiB   float64 `json:"diskGiB"`
	DiskPath  string  `json:"diskPath,omitempty"`
	Disks     []Disk  `json:"disks"`
	ISO       string  `json:"iso,omitempty"`
	GPU       string  `json:"gpu"`
	Autostart bool    `json:"autostart"`
	Stats     Stats   `json:"stats"`
}

// ISO is an install image found in the helper's ISO directory. Only the base name is accepted back.
type ISO struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Host describes what the host can do; Available=false carries a human-readable Reason instead of an error, so
// the section can render on a machine without libvirt.
type Host struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Version   string `json:"version,omitempty"`
	DiskDir   string `json:"diskDir,omitempty"`
	ISODir    string `json:"isoDir,omitempty"`
	Network   string `json:"network,omitempty"`
	ISOs      []ISO  `json:"isos"`
}

// CreateSpec is the validated create request. Zero values fall back to the defaults in Normalize.
type CreateSpec struct {
	Name         string `json:"name"`
	OS           string `json:"os,omitempty"`
	VCPUs        int    `json:"vcpus"`
	MemoryMiB    int    `json:"memoryMiB"`
	DiskGiB      int    `json:"diskGiB"`
	ExtraDiskGiB []int  `json:"extraDiskGiB,omitempty"`
	GPU          string `json:"gpu,omitempty"`
	ISO          string `json:"iso,omitempty"`
	Start        bool   `json:"start"`
}

// Console is one attached serial console: bytes to/from the guest, plus window resizing.
type Console interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
}

// Backend is implemented by Priv (helper) and Mock (demo/tests).
type Backend interface {
	Host(ctx context.Context) (Host, error)
	List(ctx context.Context) ([]VM, error)
	Create(ctx context.Context, spec CreateSpec) (VM, error)
	Action(ctx context.Context, name, action string) error
	Delete(ctx context.Context, name string) error
	Console(ctx context.Context, name string, cols, rows uint16) (Console, error)
}

// Service is the API-facing layer.
type Service struct {
	B Backend
}

// Host reports availability. A backend failure degrades to Available=false instead of failing the section.
func (s *Service) Host(ctx context.Context) Host {
	if s == nil || s.B == nil {
		return Host{Available: false, Reason: "no virtualization backend configured", ISOs: []ISO{}}
	}
	h, err := s.B.Host(ctx)
	if err != nil {
		return Host{Available: false, Reason: err.Error(), ISOs: []ISO{}}
	}
	if h.ISOs == nil {
		h.ISOs = []ISO{}
	}
	return h
}

// List returns every domain, sorted by name.
func (s *Service) List(ctx context.Context) ([]VM, error) {
	if s == nil || s.B == nil {
		return []VM{}, nil
	}
	items, err := s.B.List(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []VM{}
	}
	for i := range items {
		if items[i].Disks == nil {
			items[i].Disks = []Disk{}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

// Create validates a request before touching the host. The ISO must be one the host reports, never a path.
func (s *Service) Create(ctx context.Context, spec CreateSpec) (VM, error) {
	spec, err := Normalize(spec)
	if err != nil {
		return VM{}, err
	}
	if s == nil || s.B == nil {
		return VM{}, ErrUnavailable
	}
	host, err := s.B.Host(ctx)
	if err == nil {
		if !host.Available {
			return VM{}, fmt.Errorf("%w: %s", ErrUnavailable, host.Reason)
		}
		if spec.ISO != "" && !hasISO(host.ISOs, spec.ISO) {
			return VM{}, fmt.Errorf("%w: ISO image %q is not in %s", ErrInvalid, spec.ISO, host.ISODir)
		}
	}
	return s.B.Create(ctx, spec)
}

// Action starts, shuts down, forces off or reboots one domain.
func (s *Service) Action(ctx context.Context, name, action string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if !ValidAction(action) {
		return fmt.Errorf("%w: action must be start|shutdown|stop|reboot", ErrInvalid)
	}
	if s == nil || s.B == nil {
		return ErrUnavailable
	}
	return s.B.Action(ctx, name, action)
}

// Delete removes a domain and its Yubeos-managed disks. The caller must type the name back (like pool destroy).
func (s *Service) Delete(ctx context.Context, name, typed string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if typed != name {
		return fmt.Errorf("%w: type the name of the virtual machine to confirm", ErrInvalid)
	}
	if s == nil || s.B == nil {
		return ErrUnavailable
	}
	return s.B.Delete(ctx, name)
}

// Console opens the serial console of a running domain.
func (s *Service) Console(ctx context.Context, name string, cols, rows uint16) (Console, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if cols == 0 || rows == 0 || cols > 1000 || rows > 1000 {
		return nil, fmt.Errorf("%w: cols and rows must be 1..1000", ErrInvalid)
	}
	if s == nil || s.B == nil {
		return nil, ErrUnavailable
	}
	return s.B.Console(ctx, name, cols, rows)
}

var nameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$`)

// ValidateName enforces the same naming rule in the API, the service and the helper.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%w: the name must be 1-31 lowercase letters, digits or hyphens, starting with a letter", ErrInvalid)
	}
	return nil
}

// ValidAction reports whether action is in the allow-list (no arbitrary libvirt command reaches the helper).
func ValidAction(action string) bool {
	switch action {
	case ActionStart, ActionShutdown, ActionStop, ActionReboot:
		return true
	}
	return false
}

// ValidGPU reports whether gpu is one of the offered video models.
func ValidGPU(gpu string) bool {
	switch gpu {
	case GPUNone, GPUVirtio, GPUVirgl:
		return true
	}
	return false
}

// Normalize trims, applies defaults and validates a create request.
func Normalize(spec CreateSpec) (CreateSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.ISO = strings.TrimSpace(spec.ISO)
	spec.OS = strings.TrimSpace(spec.OS)
	spec.GPU = strings.TrimSpace(spec.GPU)
	if err := ValidateName(spec.Name); err != nil {
		return CreateSpec{}, err
	}
	if spec.VCPUs == 0 {
		spec.VCPUs = 2
	}
	if spec.MemoryMiB == 0 {
		spec.MemoryMiB = 2048
	}
	if spec.DiskGiB == 0 {
		spec.DiskGiB = 20
	}
	if spec.GPU == "" {
		spec.GPU = GPUVirtio
	}
	if spec.VCPUs < 1 || spec.VCPUs > 32 {
		return CreateSpec{}, fmt.Errorf("%w: vcpus must be between 1 and 32", ErrInvalid)
	}
	if spec.MemoryMiB < 256 || spec.MemoryMiB > 262144 {
		return CreateSpec{}, fmt.Errorf("%w: memoryMiB must be between 256 and 262144", ErrInvalid)
	}
	if spec.DiskGiB < 1 || spec.DiskGiB > 4096 {
		return CreateSpec{}, fmt.Errorf("%w: diskGiB must be between 1 and 4096", ErrInvalid)
	}
	if len(spec.ExtraDiskGiB) > 3 {
		return CreateSpec{}, fmt.Errorf("%w: at most 3 additional disks", ErrInvalid)
	}
	for _, size := range spec.ExtraDiskGiB {
		if size < 1 || size > 4096 {
			return CreateSpec{}, fmt.Errorf("%w: every additional disk must be between 1 and 4096 GiB", ErrInvalid)
		}
	}
	if !ValidGPU(spec.GPU) {
		return CreateSpec{}, fmt.Errorf("%w: gpu must be none, virtio or virgl", ErrInvalid)
	}
	if len(spec.OS) > 60 || strings.ContainsFunc(spec.OS, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return CreateSpec{}, fmt.Errorf("%w: os must be at most 60 printable characters", ErrInvalid)
	}
	if spec.ISO != "" {
		if strings.ContainsAny(spec.ISO, `/\`) || strings.HasPrefix(spec.ISO, ".") || !strings.HasSuffix(strings.ToLower(spec.ISO), ".iso") {
			return CreateSpec{}, fmt.Errorf("%w: iso must be the file name of an .iso image, without a path", ErrInvalid)
		}
	}
	return spec, nil
}

func hasISO(list []ISO, name string) bool {
	for _, iso := range list {
		if iso.Name == name {
			return true
		}
	}
	return false
}

// Mock is the deterministic --demo backend: three domains with fake utilisation, two install images, a fake
// serial console and no libvirt.
type Mock struct {
	mu   sync.Mutex
	vms  []VM
	isos []ISO
}

// NewMock returns the demo inventory.
func NewMock() *Mock {
	return &Mock{
		vms: []VM{
			{Name: "media-server", State: "running", OS: "Ubuntu 24.04 LTS", VCPUs: 4, MemoryMiB: 8192, DiskGiB: 64,
				DiskPath: "/var/lib/yubeos/vms/media-server.qcow2",
				Disks: []Disk{
					{Target: "vda", Path: "/var/lib/yubeos/vms/media-server.qcow2", SizeGiB: 64, UsedGiB: 18.4},
					{Target: "vdb", Path: "/var/lib/yubeos/vms/media-server.data1.qcow2", SizeGiB: 200, UsedGiB: 141.2},
				},
				ISO: "ubuntu-24.04.2-live-server-amd64.iso", GPU: GPUVirgl, Autostart: true,
				Stats: Stats{CPUPct: 7.4, MemUsedMiB: 3290}},
			{Name: "dev-sandbox", State: "stopped", OS: "Debian 12", VCPUs: 2, MemoryMiB: 4096, DiskGiB: 32,
				DiskPath: "/var/lib/yubeos/vms/dev-sandbox.qcow2",
				Disks:    []Disk{{Target: "vda", Path: "/var/lib/yubeos/vms/dev-sandbox.qcow2", SizeGiB: 32, UsedGiB: 9.1}},
				ISO:      "debian-12.5.0-amd64-netinst.iso", GPU: GPUVirtio},
			{Name: "kube-node-1", State: "running", OS: "Debian 12", VCPUs: 4, MemoryMiB: 8192, DiskGiB: 40,
				DiskPath: "/var/lib/yubeos/vms/kube-node-1.qcow2",
				Disks:    []Disk{{Target: "vda", Path: "/var/lib/yubeos/vms/kube-node-1.qcow2", SizeGiB: 40, UsedGiB: 22.8}},
				GPU:      GPUNone, Stats: Stats{CPUPct: 23.9, MemUsedMiB: 5810}},
		},
		isos: []ISO{
			{Name: "ubuntu-24.04.2-live-server-amd64.iso", SizeBytes: 2_588_178_432},
			{Name: "debian-12.5.0-amd64-netinst.iso", SizeBytes: 658_505_728},
		},
	}
}

func (m *Mock) Host(context.Context) (Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Host{Available: true, Version: "mock 8.2.2", DiskDir: "/var/lib/yubeos/vms",
		ISODir: "/var/lib/yubeos/isos", Network: "default", ISOs: append([]ISO{}, m.isos...)}, nil
}

func (m *Mock) List(context.Context) ([]VM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]VM, len(m.vms))
	for i, vm := range m.vms {
		out[i] = vm
		out[i].Disks = append([]Disk{}, vm.Disks...)
		if vm.State != "running" {
			out[i].Stats = Stats{}
		}
	}
	return out, nil
}

func (m *Mock) Create(_ context.Context, spec CreateSpec) (VM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, vm := range m.vms {
		if vm.Name == spec.Name {
			return VM{}, fmt.Errorf("%w: %s", ErrExists, spec.Name)
		}
	}
	if spec.ISO != "" && !hasISO(m.isos, spec.ISO) {
		return VM{}, fmt.Errorf("%w: ISO image %q is not available", ErrInvalid, spec.ISO)
	}
	state := "stopped"
	if spec.Start {
		state = "running"
	}
	vm := VM{Name: spec.Name, State: state, OS: spec.OS, VCPUs: spec.VCPUs, MemoryMiB: spec.MemoryMiB,
		DiskGiB: float64(spec.DiskGiB), DiskPath: "/var/lib/yubeos/vms/" + spec.Name + ".qcow2",
		Disks: []Disk{{Target: "vda", Path: "/var/lib/yubeos/vms/" + spec.Name + ".qcow2", SizeGiB: float64(spec.DiskGiB)}},
		ISO:   spec.ISO, GPU: spec.GPU}
	for i, size := range spec.ExtraDiskGiB {
		vm.Disks = append(vm.Disks, Disk{Target: fmt.Sprintf("vd%c", 'b'+rune(i)),
			Path: fmt.Sprintf("/var/lib/yubeos/vms/%s.data%d.qcow2", spec.Name, i+1), SizeGiB: float64(size)})
	}
	if state == "running" {
		vm.Stats = Stats{CPUPct: 1.2, MemUsedMiB: spec.MemoryMiB / 4}
	}
	m.vms = append(m.vms, vm)
	return vm, nil
}

func (m *Mock) Action(_ context.Context, name, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.vms {
		vm := &m.vms[i]
		if vm.Name != name {
			continue
		}
		if action == ActionStart {
			if vm.State == "running" {
				return fmt.Errorf("%w: %s is already running", ErrInvalid, name)
			}
			vm.State = "running"
			vm.Stats = Stats{CPUPct: 2.5, MemUsedMiB: vm.MemoryMiB / 4}
			return nil
		}
		if vm.State != "running" {
			return fmt.Errorf("%w: %s is not running", ErrInvalid, name)
		}
		vm.State = "stopped"
		vm.Stats = Stats{}
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNotFound, name)
}

func (m *Mock) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.vms {
		if m.vms[i].Name == name {
			m.vms = append(m.vms[:i], m.vms[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrNotFound, name)
}

// Console echoes what you type, so the demo terminal works without libvirt.
func (m *Mock) Console(_ context.Context, name string, cols, rows uint16) (Console, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := false
	for _, vm := range m.vms {
		if vm.Name == name {
			found = true
			if vm.State != "running" {
				return nil, fmt.Errorf("%w: %s is not running", ErrInvalid, name)
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	_ = cols
	_ = rows
	go func() {
		_, _ = fmt.Fprintf(outW, "Yubeos demo console — %s\r\nType anything; this console echoes it. Close the window to disconnect.\r\n", name)
		buf := make([]byte, 1024)
		for {
			n, err := inR.Read(buf)
			if n > 0 {
				_, _ = outW.Write(buf[:n])
			}
			if err != nil {
				_ = outW.Close()
				return
			}
		}
	}()
	return &mockConsole{in: inW, read: outR}, nil
}

// mockConsole writes guest input into the echo goroutine and reads its output.
type mockConsole struct {
	in   *io.PipeWriter
	read *io.PipeReader
	once sync.Once
}

func (c *mockConsole) Read(p []byte) (int, error)  { return c.read.Read(p) }
func (c *mockConsole) Write(p []byte) (int, error) { return c.in.Write(p) }
func (c *mockConsole) Resize(uint16, uint16) error { return nil }
func (c *mockConsole) Close() error {
	c.once.Do(func() {
		_ = c.in.Close()
		_ = c.read.Close()
	})
	return nil
}
