package storage

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Runner runs an external command and returns its stdout. Errors carry stderr for the UI.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner is the production Runner.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return out, fmt.Errorf("%s: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return out, err
	}
	return out, nil
}

// ZFS is the real backend: it parses the stable text output of zpool/zfs, which is available on every OpenZFS
// release (JSON output needs 2.2+ and is not required).
type ZFS struct {
	Run Runner
	// Disks supplies the inventory (shared with the read-only list); needed to map pool members.
	DisksFn func(context.Context) ([]Disk, error)
}

// Capabilities probes the installed OpenZFS.
func (z ZFS) Capabilities(ctx context.Context) Capabilities {
	out, err := z.Run.Run(ctx, "zpool", "version")
	if err != nil {
		return Capabilities{Provider: "plain", CanWrite: false, Reason: "OpenZFS not installed"}
	}
	return Capabilities{Provider: "zfs", ZFSVersion: strings.TrimSpace(string(out)), CanWrite: true}
}

// Disks returns the inventory from DisksFn, annotated with pool membership derived from the pool topology.
func (z ZFS) Disks(ctx context.Context) ([]Disk, error) {
	if z.DisksFn == nil {
		return nil, ErrNotSupported
	}
	disks, err := z.DisksFn(ctx)
	if err != nil {
		return nil, err
	}
	pools, perr := z.Pools(ctx)
	if perr != nil {
		return disks, nil // no ZFS: the inventory is still useful
	}
	owner := map[string]string{}
	for _, p := range pools {
		for _, v := range p.VDevs {
			collectLeaves(v, p.Name, owner)
		}
	}
	for i := range disks {
		if name, ok := owner[disks[i].Device]; ok {
			disks[i].Pool = name
		}
	}
	return disks, nil
}

func collectLeaves(v VDev, pool string, owner map[string]string) {
	if len(v.Children) == 0 {
		name := v.Name
		owner[name] = pool
		if i := strings.LastIndexAny(name, "/"); i >= 0 {
			owner[name[i+1:]] = pool
		}
		return
	}
	for _, c := range v.Children {
		collectLeaves(c, pool, owner)
	}
}

// Pools lists pools and their status.
func (z ZFS) Pools(ctx context.Context) ([]Pool, error) {
	out, err := z.Run.Run(ctx, "zpool", "list", "-H", "-p", "-o", "name,size,alloc,free,health,cap,frag")
	if err != nil {
		return nil, err
	}
	pools := ParsePoolList(string(out))
	for i := range pools {
		if st, serr := z.Run.Run(ctx, "zpool", "status", "-p", "-L", pools[i].Name); serr == nil {
			ApplyPoolStatus(&pools[i], string(st))
		}
	}
	return pools, nil
}

// ParsePoolList parses `zpool list -H -p -o name,size,alloc,free,health,cap,frag`.
func ParsePoolList(text string) []Pool {
	out := []Pool{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		p := Pool{Name: f[0], Health: normalizeHealth(f[4])}
		p.SizeBytes = parseInt64(f[1])
		p.AllocatedBytes = parseInt64(f[2])
		p.FreeBytes = parseInt64(f[3])
		if len(f) > 5 {
			p.CapacityPct = int(parseInt64(strings.TrimSuffix(f[5], "%")))
		}
		if len(f) > 6 {
			p.FragmentationPct = int(parseInt64(strings.TrimSuffix(f[6], "%")))
		}
		out = append(out, p)
	}
	return out
}

// ApplyPoolStatus fills scan/errors/topology from `zpool status -p` output. The config tree is indented: a row
// deeper than the previous one is its child, a row at the same or lower depth closes the current branch.
func ApplyPoolStatus(p *Pool, text string) {
	inConfig := false
	var rows []vdevRow
	var scan []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		switch {
		case strings.HasPrefix(trimmed, "scan:"):
			scan = append(scan, strings.TrimSpace(strings.TrimPrefix(trimmed, "scan:")))
			continue
		case strings.HasPrefix(trimmed, "errors:"):
			p.Errors = strings.TrimSpace(strings.TrimPrefix(trimmed, "errors:"))
			continue
		case strings.HasPrefix(trimmed, "pool:"):
			p.Name = strings.TrimSpace(strings.TrimPrefix(trimmed, "pool:"))
			continue
		case strings.HasPrefix(trimmed, "config:"):
			inConfig = true
			continue
		case strings.HasPrefix(trimmed, "NAME"):
			continue
		case strings.HasPrefix(trimmed, "state:"), strings.HasPrefix(trimmed, "status:"), strings.HasPrefix(trimmed, "action:"),
			strings.HasPrefix(trimmed, "see:"), strings.HasPrefix(trimmed, "checkpoint:"):
			inConfig = false
			continue
		}
		if !inConfig {
			continue
		}
		f := strings.Fields(trimmed)
		if len(f) < 2 {
			continue
		}
		if f[0] == p.Name {
			continue // the tree's root row repeats the pool name; its children are the top-level vdevs
		}
		v := VDev{Name: f[0], State: normalizeHealth(f[1])}
		if len(f) >= 5 {
			v.Read, v.Write, v.Cksum = parseInt64(f[2]), parseInt64(f[3]), parseInt64(f[4])
		}
		rows = append(rows, vdevRow{indent: indent, v: v})
	}
	i := 0
	p.VDevs = buildTree(rows, &i, rowsIndent(rows))
	if len(scan) > 0 {
		p.Scan = strings.Join(scan, " ")
	}
}

type vdevRow struct {
	indent int
	v      VDev
}

func rowsIndent(rows []vdevRow) int {
	if len(rows) == 0 {
		return 0
	}
	min := rows[0].indent
	for _, r := range rows {
		if r.indent < min {
			min = r.indent
		}
	}
	return min
}

// buildTree converts an indented row list into nested vdevs.
func buildTree(rows []vdevRow, i *int, indent int) []VDev {
	out := []VDev{}
	for *i < len(rows) {
		r := rows[*i]
		switch {
		case r.indent < indent:
			return out
		case r.indent == indent:
			out = append(out, r.v)
			*i++
		default:
			if len(out) == 0 { // malformed indentation: skip rather than panic
				*i++
				continue
			}
			children := buildTree(rows, i, r.indent)
			out[len(out)-1].Children = append(out[len(out)-1].Children, children...)
		}
	}
	return out
}

func normalizeHealth(s string) string {
	u := strings.ToUpper(strings.TrimSpace(s))
	switch u {
	case "ONLINE", "DEGRADED", "FAULTED", "OFFLINE", "UNAVAIL", "REMOVED", "SPARE", "AVAIL", "INUSE":
		return u
	}
	return u
}

func parseInt64(s string) int64 {
	s = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(s), "-"), "%")
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// Datasets lists the filesystems of a pool.
func (z ZFS) Datasets(ctx context.Context, pool string) ([]Dataset, error) {
	if !poolNameRE.MatchString(pool) {
		return nil, fmt.Errorf("%w: invalid pool name", ErrInvalid)
	}
	out, err := z.Run.Run(ctx, "zfs", "list", "-H", "-p", "-r", "-t", "filesystem,volume", "-o",
		"name,type,used,avail,refer,quota,mountpoint,compression", pool)
	if err != nil {
		return nil, err
	}
	return ParseDatasets(string(out)), nil
}

// Snapshots lists the direct snapshots of one dataset (`-d 1`: its own, not the children's), oldest first.
func (z ZFS) Snapshots(ctx context.Context, dataset string) ([]Snapshot, error) {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return nil, err
	}
	out, err := z.Run.Run(ctx, "zfs", "list", "-H", "-p", "-t", "snapshot", "-d", "1", "-o", "name,used,creation", "-s", "creation", name)
	if err != nil {
		return nil, err
	}
	return ParseSnapshots(string(out)), nil
}

// ParseSnapshots parses `zfs list -H -p -t snapshot -o name,used,creation`: tab-separated, sizes in bytes and creation
// in Unix seconds thanks to -p.
func ParseSnapshots(text string) []Snapshot {
	out := []Snapshot{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		dataset, short, ok := strings.Cut(f[0], "@")
		if !ok {
			continue
		}
		out = append(out, Snapshot{Name: f[0], Dataset: dataset, Short: short,
			UsedBytes: parseInt64(f[1]), Creation: parseInt64(f[2])})
	}
	return out
}

// ParseDatasets parses `zfs list -H -p` output with the column order used by Datasets().
func ParseDatasets(text string) []Dataset {
	out := []Dataset{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 8 {
			continue
		}
		d := Dataset{Name: f[0], Type: f[1], UsedBytes: parseInt64(f[2]), AvailBytes: parseInt64(f[3]),
			ReferBytes: parseInt64(f[4]), QuotaBytes: parseInt64(f[5]), Mountpoint: f[6], Compression: f[7]}
		if d.QuotaBytes < 0 {
			d.QuotaBytes = 0
		}
		if d.Mountpoint == "-" || d.Mountpoint == "none" {
			d.Mountpoint = ""
		}
		out = append(out, d)
	}
	return out
}

// Plan validates the spec and runs `zpool create -n` as an additional dry run when available.
func (z ZFS) Plan(ctx context.Context, spec PoolSpec) (Plan, error) {
	disks, err := z.DisksFn(ctx)
	if err != nil {
		return Plan{}, err
	}
	spec, err = ValidatePoolSpec(spec, disks)
	if err != nil {
		return Plan{}, err
	}
	plan := BuildPlan(spec, disks, InventoryHash(disks))
	if z.Run != nil {
		args := append(append([]string{}, plan.Command[1:]...), "-n")
		if out, derr := z.Run.Run(ctx, plan.Command[0], args...); derr == nil && len(out) > 0 {
			// zpool create -n prints the would-be configuration only with -v; ignore quiet success.
			_ = out
		} else if derr != nil {
			return Plan{}, fmt.Errorf("dry run rejected the configuration: %w", derr)
		}
	}
	return plan, nil
}

// Create executes a previously returned plan.
func (z ZFS) Create(ctx context.Context, plan Plan) error {
	if len(plan.Command) < 2 {
		return fmt.Errorf("%w: empty plan", ErrInvalid)
	}
	_, err := z.Run.Run(ctx, plan.Command[0], plan.Command[1:]...)
	return err
}

// Scrub starts or stops a scrub.
func (z ZFS) Scrub(ctx context.Context, pool, op string) error {
	if !poolNameRE.MatchString(pool) {
		return fmt.Errorf("%w: invalid pool name", ErrInvalid)
	}
	switch op {
	case "start":
		_, err := z.Run.Run(ctx, "zpool", "scrub", pool)
		return err
	case "stop":
		_, err := z.Run.Run(ctx, "zpool", "scrub", "-s", pool)
		return err
	}
	return fmt.Errorf("%w: op must be start|stop", ErrInvalid)
}

// Destroy destroys a pool. The API layer requires a step-up session and the typed pool name first.
func (z ZFS) Destroy(ctx context.Context, pool string) error {
	if !poolNameRE.MatchString(pool) {
		return fmt.Errorf("%w: invalid pool name", ErrInvalid)
	}
	_, err := z.Run.Run(ctx, "zpool", "destroy", pool)
	return err
}

// AddVDev appends a mirror/vdev to an existing pool (Phase 5d day-2).
func (z ZFS) AddVDev(ctx context.Context, pool, layout string, disks []string) error {
	if !poolNameRE.MatchString(pool) || len(disks) == 0 {
		return fmt.Errorf("%w: invalid add request", ErrInvalid)
	}
	args := []string{"add", "-f", pool}
	if layout != "" && layout != "stripe" {
		args = append(args, layout)
	}
	args = append(args, disks...)
	_, err := z.Run.Run(ctx, "zpool", args...)
	return err
}
