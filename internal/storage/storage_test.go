package storage

import (
	"context"
	"strings"
	"testing"
)

const statusHealthy = `  pool: tank
 state: ONLINE
  scan: scrub repaired 0B in 00:11:20 with 0 errors on Sun Nov  1 03:11:25 2026
config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0
	  mirror-0  ONLINE       0     0     0
	    sda     ONLINE       0     0     0
	    sdb     ONLINE       0     0     0
	  sdc       ONLINE       0     0     0

errors: No known data errors
`

const statusDegraded = `  pool: backup
 state: DEGRADED
status: One or more devices has experienced an unrecoverable error.
action: Replace the faulted device, then run 'zpool replace'.
  scan: resilver in progress since Sun Nov 23 03:11:02 2026
	1.20T / 2.4T scanned at 1.1G/s, 900G / 2.4T issued
config:

	NAME          STATE     READ WRITE CKSUM
	backup        DEGRADED     0     0     0
	  raidz2-0    DEGRADED     0     0     0
	    sdc       ONLINE       0     0     0
	    sdd       FAULTED      3     0     0  too many errors
	    sde       ONLINE       0     0     0

errors: No known data errors
`

func TestParsePoolList(t *testing.T) {
	out := ParsePoolList("tank\t2000398934016\t600000000000\t1400398934016\tONLINE\t30\t4\nbackup\t4000000000000\t3000000000000\t1000000000000\tDEGRADED\t75\t31\n")
	if len(out) != 2 {
		t.Fatalf("pools = %+v", out)
	}
	p := out[0]
	if p.Name != "tank" || p.SizeBytes != 2000398934016 || p.Health != "ONLINE" || p.CapacityPct != 30 || p.FragmentationPct != 4 {
		t.Fatalf("tank = %+v", p)
	}
	if out[1].Health != "DEGRADED" {
		t.Fatalf("backup = %+v", out[1])
	}
}

func TestApplyPoolStatus(t *testing.T) {
	var p Pool
	ApplyPoolStatus(&p, statusHealthy)
	if len(p.VDevs) != 2 {
		t.Fatalf("top-level vdevs = %+v", p.VDevs)
	}
	if p.VDevs[0].Name != "mirror-0" || len(p.VDevs[0].Children) != 2 || p.VDevs[0].Children[1].Name != "sdb" {
		t.Fatalf("mirror = %+v", p.VDevs[0])
	}
	if p.VDevs[1].Name != "sdc" {
		t.Fatalf("second vdev = %+v", p.VDevs[1])
	}
	if !strings.Contains(p.Scan, "scrub repaired") || p.Errors != "No known data errors" {
		t.Fatalf("scan/errors = %q / %q", p.Scan, p.Errors)
	}

	var d Pool
	ApplyPoolStatus(&d, statusDegraded)
	if d.VDevs[0].Children[1].State != "FAULTED" || d.VDevs[0].Children[1].Cksum != 0 {
		t.Fatalf("faulted child = %+v", d.VDevs[0].Children[1])
	}
	if !strings.Contains(d.Scan, "resilver in progress") {
		t.Fatalf("scan = %q", d.Scan)
	}
}

func TestParseDatasets(t *testing.T) {
	out := ParseDatasets("tank\tfilesystem\t120000000000\t1400000000000\t1048576\t0\t/mnt/tank\tlz4\n" +
		"tank/backups\tfilesystem\t96636764160\t1400000000000\t96636764160\t214748364800\t/mnt/tank/backups\tzstd\n")
	if len(out) != 2 || out[1].QuotaBytes != 214748364800 || out[1].Compression != "zstd" {
		t.Fatalf("datasets = %+v", out)
	}
}

func TestValidatePoolSpecRefusesUnsafeDisks(t *testing.T) {
	disks := []Disk{
		{ID: "a", SizeBytes: 4 << 40},
		{ID: "b", SizeBytes: 4 << 40},
		{ID: "boot", SizeBytes: 1 << 40, Boot: true},
		{ID: "mounted", SizeBytes: 4 << 40, Mountpoints: []string{"/mnt/x"}},
		{ID: "member", SizeBytes: 4 << 40, Pool: "tank"},
		{ID: "usb", SizeBytes: 4 << 40, Removable: true},
	}
	if _, err := ValidatePoolSpec(PoolSpec{Name: "new", Layout: "mirror", Disks: []string{"a", "b"}}, disks); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	for _, id := range []string{"boot", "mounted", "member", "usb", "nope"} {
		if _, err := ValidatePoolSpec(PoolSpec{Name: "new", Layout: "mirror", Disks: []string{"a", id}}, disks); err == nil {
			t.Fatalf("disk %q accepted", id)
		}
	}
	if _, err := ValidatePoolSpec(PoolSpec{Name: "mirror", Layout: "mirror", Disks: []string{"a", "b"}}, disks); err == nil {
		t.Fatal("reserved name accepted")
	}
	if _, err := ValidatePoolSpec(PoolSpec{Name: "new", Layout: "raidz2", Disks: []string{"a", "b"}}, disks); err == nil {
		t.Fatal("too few disks accepted")
	}
	if _, err := ValidatePoolSpec(PoolSpec{Name: "new", Layout: "stripe", Disks: []string{"a"}}, disks); err != nil {
		t.Fatalf("single-disk stripe rejected: %v", err)
	}
}

func TestPlanFlow(t *testing.T) {
	m := NewMock()
	svc := &Service{B: m, Meta: &MetaMem{}, Plans: NewPlans()}
	ctx := context.Background()

	plan, err := svc.PlanPool(ctx, PoolSpec{Name: "media", Layout: "raidz2", Disks: []string{"ata-DEMO-SPARE-5", "ata-DEMO-SPARE-6", "ata-DEMO-SPARE-7", "ata-DEMO-SPARE-8"}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ID == "" || plan.PoolName != "media" || plan.Command[0] != "zpool" || plan.Command[1] != "create" {
		t.Fatalf("plan = %+v", plan)
	}
	if !strings.Contains(strings.Join(plan.Command, " "), "media raidz2 ata-DEMO-SPARE-5") {
		t.Fatalf("command = %v", plan.Command)
	}
	if _, err := svc.CreatePool(ctx, plan.ID, "wrong"); err == nil {
		t.Fatal("wrong typed name accepted")
	}
	if plan.ID == "" {
		t.Fatal("plan lost after a failed confirmation")
	}
	// The failed attempt does not consume the plan; a correct one does.
	if _, err := svc.CreatePool(ctx, plan.ID, "media"); err != nil {
		t.Fatalf("create: %v", err)
	}
	created, _ := m.Actions()
	if len(created) != 1 {
		t.Fatalf("create was not executed: %v", created)
	}
	if _, err := svc.CreatePool(ctx, plan.ID, "media"); err == nil {
		t.Fatal("a plan was executed twice")
	}

	if err := svc.Scrub(ctx, "tank", "start"); err != nil {
		t.Fatal(err)
	}
	_, scrubs := m.Actions()
	if len(scrubs) != 1 || scrubs[0] != "tank:start" {
		t.Fatalf("scrubs = %v", scrubs)
	}
	if err := svc.DestroyPool(ctx, "tank", "tank"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DestroyPool(ctx, "nope", "nope"); err == nil {
		t.Fatal("destroying a missing pool succeeded")
	}
}

func TestServiceMergesMetaAndSystemTags(t *testing.T) {
	meta := &MetaMem{}
	svc := &Service{B: NewMock(), Meta: meta, Plans: NewPlans()}
	ctx := context.Background()
	if _, err := svc.SetMeta(ctx, "ata-DEMO-SPARE-5", Meta{Alias: "Spare shelf", Tags: []string{"cold"}}); err != nil {
		t.Fatal(err)
	}
	disks, err := svc.Disks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var spare *Disk
	for i := range disks {
		if disks[i].ID == "ata-DEMO-SPARE-5" {
			spare = &disks[i]
		}
	}
	if spare == nil || spare.Alias != "Spare shelf" || !hasTag(spare.Tags, "cold") || !hasTag(spare.Tags, "UNUSED") {
		t.Fatalf("spare = %+v", spare)
	}
	var boot *Disk
	for i := range disks {
		if disks[i].Boot {
			boot = &disks[i]
		}
	}
	if boot == nil || !hasTag(boot.Tags, "MAIN OS") || !hasTag(boot.Tags, "POOL:tank") {
		t.Fatalf("boot = %+v", boot)
	}
	if _, err := svc.SetMeta(ctx, "ghost", Meta{}); err != ErrNotFound {
		t.Fatalf("unknown disk: %v", err)
	}
	if _, err := svc.SetMeta(ctx, "ata-DEMO-SPARE-5", Meta{Alias: strings.Repeat("x", 41)}); err == nil {
		t.Fatal("over-long alias accepted")
	}
}

func TestMockExportRemovesThePoolWithoutTouchingItsData(t *testing.T) {
	ctx := context.Background()
	m := NewMock()
	svc := &Service{B: m}
	if err := svc.ExportPool(ctx, "backup", "backup"); err != nil {
		t.Fatal(err)
	}
	pools, err := svc.Pools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pools {
		if p.Name == "backup" {
			t.Fatal("an exported pool is still listed")
		}
	}
	if len(pools) != 1 || pools[0].Name != "tank" {
		t.Fatalf("remaining pools = %+v", pools)
	}
	if err := svc.ExportPool(ctx, "backup", "backup"); err == nil {
		t.Fatal("exporting a pool twice succeeded")
	}
}

func TestParseSMARTJSON(t *testing.T) {
	passed, temp, hours, ok := ParseSMARTJSON([]byte(`{"smart_status":{"passed":true},"temperature":{"current":37},"power_on_time":{"hours":900}}`))
	if !ok || !passed || temp != 37 || hours != 900 {
		t.Fatalf("smart = %v %v %v %v", passed, temp, hours, ok)
	}
	if _, _, _, ok := ParseSMARTJSON([]byte("not json")); ok {
		t.Fatal("garbage parsed as SMART JSON")
	}
}
