package vms

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNormalizeAppliesDefaults(t *testing.T) {
	spec, err := Normalize(CreateSpec{Name: " media-server "})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if spec.Name != "media-server" || spec.VCPUs != 2 || spec.MemoryMiB != 2048 || spec.DiskGiB != 20 {
		t.Fatalf("unexpected defaults: %+v", spec)
	}
}

func TestNormalizeRejectsInvalidRequests(t *testing.T) {
	cases := map[string]CreateSpec{
		"uppercase":      {Name: "Media"},
		"leading digit":  {Name: "1vm"},
		"trailing dash":  {Name: "vm-"},
		"too long":       {Name: "a" + strings.Repeat("b", 31)},
		"too many vcpus": {Name: "vm", VCPUs: 33},
		"too little ram": {Name: "vm", MemoryMiB: 100},
		"disk too big":   {Name: "vm", DiskGiB: 5000},
		"iso path":       {Name: "vm", ISO: "../x.iso"},
		"iso extension":  {Name: "vm", ISO: "image.img"},
	}
	for name, spec := range cases {
		if _, err := Normalize(spec); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: expected ErrInvalid, got %v", name, err)
		}
	}
}

func TestMockLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := &Service{B: NewMock()}

	host := svc.Host(ctx)
	if !host.Available || len(host.ISOs) != 2 {
		t.Fatalf("unexpected host: %+v", host)
	}
	items, err := svc.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 3 || items[0].Name != "dev-sandbox" || items[1].Name != "kube-node-1" {
		t.Fatalf("expected a name-sorted inventory, got %+v", items)
	}

	vm, err := svc.Create(ctx, CreateSpec{Name: "web-1", VCPUs: 1, MemoryMiB: 512, DiskGiB: 5, ISO: "debian-12.5.0-amd64-netinst.iso", Start: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if vm.State != "running" || vm.DiskPath != "/var/lib/yubeos/vms/web-1.qcow2" {
		t.Fatalf("unexpected VM: %+v", vm)
	}
	if _, err := svc.Create(ctx, CreateSpec{Name: "web-1"}); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}
	if _, err := svc.Create(ctx, CreateSpec{Name: "web-2", ISO: "missing.iso"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for an unknown ISO, got %v", err)
	}

	if err := svc.Action(ctx, "web-1", ActionShutdown); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := svc.Action(ctx, "web-1", ActionShutdown); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid shutting down a stopped VM, got %v", err)
	}
	if err := svc.Action(ctx, "web-1", "format"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for an unknown action, got %v", err)
	}
	if err := svc.Action(ctx, "nope", ActionStart); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := svc.Delete(ctx, "web-1", "wrong"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected the typed name to be required, got %v", err)
	}
	if err := svc.Delete(ctx, "web-1", "web-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := svc.Delete(ctx, "web-1", "web-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestNormalizeGPUAndDisks(t *testing.T) {
	spec, err := Normalize(CreateSpec{Name: "vm", GPU: "virgl", OS: "Ubuntu 24.04", ExtraDiskGiB: []int{50, 100}})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if spec.GPU != GPUVirgl || len(spec.ExtraDiskGiB) != 2 {
		t.Fatalf("unexpected spec: %+v", spec)
	}
	defaults, err := Normalize(CreateSpec{Name: "vm"})
	if err != nil || defaults.GPU != GPUVirtio {
		t.Fatalf("expected virtio by default, got %+v (%v)", defaults, err)
	}
	cases := map[string]CreateSpec{
		"unknown gpu":    {Name: "vm", GPU: "passthrough"},
		"too many disks": {Name: "vm", ExtraDiskGiB: []int{1, 2, 3, 4}},
		"zero disk":      {Name: "vm", ExtraDiskGiB: []int{0}},
		"os too long":    {Name: "vm", OS: strings.Repeat("x", 61)},
	}
	for name, spec := range cases {
		if _, err := Normalize(spec); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: expected ErrInvalid, got %v", name, err)
		}
	}
}

func TestMockConsole(t *testing.T) {
	ctx := context.Background()
	svc := &Service{B: NewMock()}
	if _, err := svc.Console(ctx, "dev-sandbox", 120, 32); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected a stopped machine to refuse the console, got %v", err)
	}
	if _, err := svc.Console(ctx, "missing", 120, 32); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	con, err := svc.Console(ctx, "media-server", 120, 32)
	if err != nil {
		t.Fatalf("Console: %v", err)
	}
	defer con.Close()

	banner := make([]byte, 128)
	done := make(chan int, 1)
	go func() {
		n, _ := con.Read(banner)
		done <- n
	}()
	select {
	case n := <-done:
		if n == 0 || !strings.Contains(string(banner[:n]), "demo console") {
			t.Fatalf("unexpected banner: %q", string(banner[:n]))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the demo console sent no banner")
	}
}

func TestServiceWithoutBackend(t *testing.T) {
	ctx := context.Background()
	svc := &Service{}
	if host := svc.Host(ctx); host.Available || host.Reason == "" {
		t.Fatalf("expected an unavailable host, got %+v", host)
	}
	if items, err := svc.List(ctx); err != nil || len(items) != 0 {
		t.Fatalf("expected an empty list, got %v %v", items, err)
	}
	if _, err := svc.Create(ctx, CreateSpec{Name: "vm"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
	if err := svc.Action(ctx, "vm", ActionStart); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}
