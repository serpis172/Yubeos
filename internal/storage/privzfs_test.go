package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

type recordingCaller struct {
	method string
	params map[string]any
	err    error
}

func (r *recordingCaller) Call(_ context.Context, method string, _ priv.Meta, params, _ any) error {
	r.method = method
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	r.params = map[string]any{}
	return json.Unmarshal(b, &r.params)
}

// fakeBackend satisfies Backend for tests that must not touch ZFS.
type fakeBackend struct {
	disks    []Disk
	created  []Plan
	scrubs   []string
	killed   []string
	exported []string
}

func (f *fakeBackend) Capabilities(context.Context) Capabilities {
	return Capabilities{Provider: "zfs"}
}
func (f *fakeBackend) Disks(context.Context) ([]Disk, error) { return f.disks, nil }
func (f *fakeBackend) Pools(context.Context) ([]Pool, error) { return nil, nil }
func (f *fakeBackend) Datasets(context.Context, string) ([]Dataset, error) {
	return nil, nil
}
func (f *fakeBackend) Plan(_ context.Context, spec PoolSpec) (Plan, error) {
	return BuildPlan(spec, f.disks, InventoryHash(f.disks)), nil
}
func (f *fakeBackend) Create(_ context.Context, p Plan) error {
	f.created = append(f.created, p)
	return nil
}
func (f *fakeBackend) Scrub(_ context.Context, pool, op string) error {
	f.scrubs = append(f.scrubs, pool+"/"+op)
	return nil
}
func (f *fakeBackend) Destroy(_ context.Context, pool string) error {
	f.killed = append(f.killed, pool)
	return nil
}
func (f *fakeBackend) Export(_ context.Context, pool string) error {
	f.exported = append(f.exported, pool)
	return nil
}

func mirrorSpec() PoolSpec {
	return PoolSpec{Name: "tank", Layout: "mirror", Disks: []string{"/dev/sda", "/dev/sdb"}, Ashift: 12, Compression: "lz4"}
}

func TestPrivilegedZFSSendsTheIntentNotTheArgv(t *testing.T) {
	rec := &recordingCaller{}
	plan := BuildPlan(mirrorSpec(), nil, "inv")
	if err := (&PrivilegedZFS{Caller: rec}).Create(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if rec.method != "storage.pool.create" || rec.params["pool"] != "tank" || rec.params["layout"] != "mirror" {
		t.Fatalf("call = %s %+v", rec.method, rec.params)
	}
	if _, ok := rec.params["command"]; ok {
		t.Fatal("the daemon must not forward an argv the helper has to trust")
	}
	disks, _ := rec.params["disks"].([]any)
	if len(disks) != 2 || disks[0] != "/dev/sda" {
		t.Fatalf("disks = %v", rec.params["disks"])
	}
	if rec.params["ashift"] != float64(12) || rec.params["compression"] != "lz4" {
		t.Fatalf("params = %+v", rec.params)
	}
}

func TestPrivilegedZFSRejectsPlansWithoutSpec(t *testing.T) {
	p := PrivilegedZFS{Caller: &recordingCaller{}}
	if err := p.Create(context.Background(), Plan{PoolName: "tank"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if err := (&PrivilegedZFS{}).Destroy(context.Background(), "tank"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("err = %v, want ErrNotSupported", err)
	}
}

func TestPrivilegedZFSScrubAndDestroy(t *testing.T) {
	rec := &recordingCaller{}
	p := &PrivilegedZFS{Caller: rec}
	if err := p.Scrub(context.Background(), "tank", "start"); err != nil || rec.method != "storage.pool.scrub" {
		t.Fatalf("scrub: %v %s", err, rec.method)
	}
	if err := p.Destroy(context.Background(), "tank"); err != nil || rec.method != "storage.pool.destroy" {
		t.Fatalf("destroy: %v %s", err, rec.method)
	}
	if err := p.Export(context.Background(), "tank"); err != nil || rec.method != "storage.pool.export" {
		t.Fatalf("export: %v %s", err, rec.method)
	}
	if rec.params["pool"] != "tank" {
		t.Fatalf("export params = %+v", rec.params)
	}
}

func TestServiceUsesTheWriterWhenSet(t *testing.T) {
	b := &fakeBackend{disks: []Disk{{ID: "/dev/sda"}, {ID: "/dev/sdb"}}}
	w := &recordingCaller{}
	svc := &Service{B: b, Plans: NewPlans(), Writes: &PrivilegedZFS{Caller: w}}
	plan, err := svc.PlanPool(context.Background(), mirrorSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreatePool(context.Background(), plan.ID, "tank"); err != nil {
		t.Fatal(err)
	}
	if w.method != "storage.pool.create" {
		t.Fatalf("writer not used: %q", w.method)
	}
	if len(b.created) != 0 {
		t.Fatal("the unprivileged backend must not run zpool when a writer is configured")
	}
	if err := svc.Scrub(context.Background(), "tank", "start"); err != nil || w.method != "storage.pool.scrub" {
		t.Fatalf("scrub: %v %q", err, w.method)
	}
	if err := svc.DestroyPool(context.Background(), "tank", "tank"); err != nil || w.method != "storage.pool.destroy" {
		t.Fatalf("destroy: %v %q", err, w.method)
	}
	if err := svc.ExportPool(context.Background(), "tank", "wrong"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("export with the wrong typed name = %v, want ErrInvalid", err)
	}
	if err := svc.ExportPool(context.Background(), "tank", "tank"); err != nil || w.method != "storage.pool.export" {
		t.Fatalf("export: %v %q", err, w.method)
	}
	if len(b.scrubs)+len(b.killed)+len(b.exported) != 0 {
		t.Fatal("backend ran a mutating command")
	}
}

// The spec is server-side state: it must never reach the browser through the plan JSON.
func TestPlanJSONHidesTheSpec(t *testing.T) {
	b, err := json.Marshal(BuildPlan(mirrorSpec(), nil, "inv"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["Spec"]; ok {
		t.Fatalf("spec leaked into the API payload: %s", b)
	}
}
