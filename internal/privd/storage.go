package privd

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// ZFS pool writes run here, not in the daemon: the packaged `yubeosd` runs as an unprivileged account without
// access to /dev/zfs, so `zpool create/scrub/destroy` executed there fail with EPERM and only the mock backend
// works on a real install. The helper receives the validated intent and rebuilds the argv itself, so a
// compromised daemon cannot smuggle a flag (`-o altroot=/`, a second `-f`, a path outside /dev) into a root
// command.
var (
	zfsPoolNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)
	zfsDiskPathRE = regexp.MustCompile(`^/dev/(disk/(by-id|by-path)/)?[A-Za-z0-9][A-Za-z0-9._:+-]{0,200}$`)
	zfsLayouts    = map[string]bool{"stripe": true, "mirror": true, "raidz1": true, "raidz2": true, "raidz3": true}
	zfsCompress   = map[string]bool{"lz4": true, "zstd": true, "gzip": true, "off": true}
)

type poolCreateParams struct {
	Pool        string   `json:"pool"`
	Layout      string   `json:"layout"`
	Disks       []string `json:"disks"`
	Ashift      int      `json:"ashift"`
	Compression string   `json:"compression"`
	Atime       *bool    `json:"atime,omitempty"`
}

type poolParams struct {
	Pool string `json:"pool"`
}

type scrubParams struct {
	Pool string `json:"pool"`
	Op   string `json:"op"` // start | stop
}

// RegisterStorage adds the mutating pool methods (docs/modules/storage.md §8).
func RegisterStorage(s *Server) {
	s.Register(Method{Name: "storage.pool.create", Class: Mutate, Handle: poolCreate})
	s.Register(Method{Name: "storage.pool.scrub", Class: Mutate, Handle: poolScrub})
	s.Register(Method{Name: "storage.pool.destroy", Class: Destructive, Handle: poolDestroy})
	s.Register(Method{Name: "storage.pool.export", Class: Mutate, Handle: poolExport})
}

func poolCreate(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[poolCreateParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkPoolName(in.Pool); pe != nil {
		return nil, pe
	}
	if pe := checkPoolDisks(in.Disks); pe != nil {
		return nil, pe
	}
	if !zfsLayouts[in.Layout] {
		return nil, priv.Errorf(priv.CodeInvalidParams, "layout must be stripe, mirror or raidz1..3")
	}
	if in.Ashift < 9 || in.Ashift > 16 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "ashift must be 9..16")
	}
	if !zfsCompress[in.Compression] {
		return nil, priv.Errorf(priv.CodeInvalidParams, "compression must be lz4, zstd, gzip or off")
	}
	// Same argv the daemon previews in the plan (storage.BuildPlan): -f is required because the whole point of the
	// plan is a disk the operator confirmed, and every stop on the way here checked it is not boot/mounted/pool.
	args := []string{"create", "-f", "-o", fmt.Sprintf("ashift=%d", in.Ashift), "-O", "compression=" + in.Compression}
	if in.Atime != nil && !*in.Atime {
		args = append(args, "-O", "atime=off")
	}
	args = append(args, in.Pool)
	switch in.Layout {
	case "stripe":
		args = append(args, in.Disks...)
	case "mirror":
		args = append(args, "mirror")
		args = append(args, in.Disks...)
	default: // raidz1/2/3 share the syntax
		args = append(args, in.Layout)
		args = append(args, in.Disks...)
	}
	return runZpool(ctx, 2*time.Minute, args...)
}

func poolScrub(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[scrubParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkPoolName(in.Pool); pe != nil {
		return nil, pe
	}
	switch in.Op {
	case "start":
		return runZpool(ctx, time.Minute, "scrub", in.Pool)
	case "stop":
		return runZpool(ctx, time.Minute, "scrub", "-s", in.Pool)
	}
	return nil, priv.Errorf(priv.CodeInvalidParams, "op must be start or stop")
}

func poolDestroy(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[poolParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkPoolName(in.Pool); pe != nil {
		return nil, pe
	}
	return runZpool(ctx, 2*time.Minute, "destroy", in.Pool)
}

// poolExport unmounts a pool; nothing is deleted, but the datasets disappear from this host until an import, so it is
// a separate mutating method rather than a flag on destroy.
func poolExport(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[poolParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkPoolName(in.Pool); pe != nil {
		return nil, pe
	}
	return runZpool(ctx, 2*time.Minute, "export", in.Pool)
}

func checkPoolName(pool string) *priv.Error {
	if !zfsPoolNameRE.MatchString(pool) {
		return priv.Errorf(priv.CodeInvalidParams, "invalid pool name")
	}
	return nil
}

func checkPoolDisks(disks []string) *priv.Error {
	if len(disks) == 0 || len(disks) > 64 {
		return priv.Errorf(priv.CodeInvalidParams, "a pool needs 1..64 disks")
	}
	seen := make(map[string]bool, len(disks))
	for _, d := range disks {
		if !zfsDiskPathRE.MatchString(d) || strings.Contains(d, "..") {
			return priv.Errorf(priv.CodeInvalidParams, "invalid disk %q", d)
		}
		if seen[d] {
			return priv.Errorf(priv.CodeInvalidParams, "disk %q appears twice", d)
		}
		seen[d] = true
	}
	return nil
}

// runZpool executes exactly one allow-listed zpool subcommand and returns its output for the UI.
func runZpool(ctx context.Context, timeout time.Duration, args ...string) (any, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(cctx, "zpool", args...).CombinedOutput()
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "zpool %s failed: %s", args[0], strings.TrimSpace(string(out)))
	}
	return map[string]string{"output": strings.TrimSpace(string(out))}, nil
}
