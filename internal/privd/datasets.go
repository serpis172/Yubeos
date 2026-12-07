package privd

import (
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Dataset and snapshot writes (docs/ROADMAP.md Item 6). Like storage.pool.*, the helper receives the validated intent
// and rebuilds the argv itself: the daemon can choose a name, a quota and a snapshot, never a flag.
var (
	zfsDatasetNameRE  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}(/[A-Za-z0-9_.:-]{1,64}){0,8}$`)
	zfsSnapshotNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	zfsCompression    = map[string]bool{"lz4": true, "zstd": true, "gzip": true, "off": true}
)

type datasetCreateParams struct {
	Pool        string `json:"pool"`
	Name        string `json:"name"`
	QuotaBytes  int64  `json:"quotaBytes"`
	Compression string `json:"compression"`
}

type datasetSetParams struct {
	Dataset     string  `json:"dataset"`
	QuotaBytes  *int64  `json:"quotaBytes,omitempty"`
	Compression *string `json:"compression,omitempty"`
}

type datasetRenameParams struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type datasetDestroyParams struct {
	Dataset   string `json:"dataset"`
	Recursive bool   `json:"recursive"`
}

type snapshotParams struct {
	Dataset  string `json:"dataset"`
	Snapshot string `json:"snapshot"`
}

type snapshotPruneParams struct {
	Dataset   string   `json:"dataset"`
	Snapshots []string `json:"snapshots"`
}

// RegisterDatasets adds the dataset and snapshot methods.
func RegisterDatasets(s *Server) {
	s.Register(Method{Name: "storage.dataset.create", Class: Mutate, Handle: datasetCreate})
	s.Register(Method{Name: "storage.dataset.set", Class: Mutate, Handle: datasetSet})
	s.Register(Method{Name: "storage.dataset.rename", Class: Mutate, Handle: datasetRename})
	s.Register(Method{Name: "storage.dataset.destroy", Class: Destructive, Handle: datasetDestroy})
	s.Register(Method{Name: "storage.snapshot.create", Class: Mutate, Handle: snapshotCreate})
	s.Register(Method{Name: "storage.snapshot.destroy", Class: Destructive, Handle: snapshotDestroy})
	s.Register(Method{Name: "storage.snapshot.rollback", Class: Destructive, Handle: snapshotRollback})
	s.Register(Method{Name: "storage.snapshot.prune", Class: Destructive, Handle: snapshotPrune})
}

func datasetCreate(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[datasetCreateParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkPoolName(in.Pool); pe != nil {
		return nil, pe
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || strings.Contains(name, "@") || strings.HasPrefix(name, "-") || strings.Contains(name, "..") {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid dataset name")
	}
	full := in.Pool + "/" + name
	if pe := checkDataset(full); pe != nil {
		return nil, pe
	}
	if in.QuotaBytes < 0 || in.QuotaBytes > int64(1)<<50 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid quota")
	}
	if !zfsCompression[in.Compression] {
		return nil, priv.Errorf(priv.CodeInvalidParams, "compression must be lz4, zstd, gzip or off")
	}
	args := []string{"create", "-o", "compression=" + in.Compression}
	if in.QuotaBytes > 0 {
		args = append(args, "-o", "quota="+strconv.FormatInt(in.QuotaBytes, 10))
	}
	args = append(args, full)
	return runZFS(ctx, args...)
}

func datasetSet(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[datasetSetParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkDataset(in.Dataset); pe != nil {
		return nil, pe
	}
	if in.QuotaBytes == nil && in.Compression == nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "nothing to change")
	}
	if in.QuotaBytes != nil {
		if *in.QuotaBytes < 0 || *in.QuotaBytes > int64(1)<<50 {
			return nil, priv.Errorf(priv.CodeInvalidParams, "invalid quota")
		}
		q := strconv.FormatInt(*in.QuotaBytes, 10)
		if *in.QuotaBytes == 0 {
			q = "none"
		}
		if _, err := runZFS(ctx, "set", "quota="+q, in.Dataset); err != nil {
			return nil, err
		}
	}
	if in.Compression != nil {
		if !zfsCompression[*in.Compression] {
			return nil, priv.Errorf(priv.CodeInvalidParams, "compression must be lz4, zstd, gzip or off")
		}
		if _, err := runZFS(ctx, "set", "compression="+*in.Compression, in.Dataset); err != nil {
			return nil, err
		}
	}
	return map[string]string{"output": "ok"}, nil
}

func datasetRename(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[datasetRenameParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkDataset(in.From); pe != nil {
		return nil, pe
	}
	if pe := checkDataset(in.To); pe != nil {
		return nil, pe
	}
	return runZFS(ctx, "rename", in.From, in.To)
}

func datasetDestroy(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[datasetDestroyParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkDataset(in.Dataset); pe != nil {
		return nil, pe
	}
	args := []string{"destroy"}
	if in.Recursive {
		args = append(args, "-r")
	}
	args = append(args, in.Dataset)
	return runZFS(ctx, args...)
}

func snapshotCreate(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSnapshot(in.Dataset, in.Snapshot); pe != nil {
		return nil, pe
	}
	return runZFS(ctx, "snapshot", in.Dataset+"@"+in.Snapshot)
}

func snapshotDestroy(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSnapshot(in.Dataset, in.Snapshot); pe != nil {
		return nil, pe
	}
	return runZFS(ctx, "destroy", in.Dataset+"@"+in.Snapshot)
}

func snapshotRollback(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSnapshot(in.Dataset, in.Snapshot); pe != nil {
		return nil, pe
	}
	// No -r: destroying the snapshots taken after this one is a separate, explicit decision.
	return runZFS(ctx, "rollback", in.Dataset+"@"+in.Snapshot)
}

func snapshotPrune(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotPruneParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkDataset(in.Dataset); pe != nil {
		return nil, pe
	}
	if len(in.Snapshots) == 0 || len(in.Snapshots) > 200 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "a prune lists 1..200 snapshots")
	}
	for _, sn := range in.Snapshots {
		if pe := checkSnapshot(in.Dataset, sn); pe != nil {
			return nil, pe
		}
	}
	destroyed := make([]string, 0, len(in.Snapshots))
	for _, sn := range in.Snapshots {
		if _, err := runZFS(ctx, "destroy", in.Dataset+"@"+sn); err != nil {
			return nil, err
		}
		destroyed = append(destroyed, in.Dataset+"@"+sn)
	}
	return map[string]any{"destroyed": destroyed}, nil
}

func checkDataset(name string) *priv.Error {
	if len(name) > 200 || strings.HasPrefix(name, "-") || strings.Contains(name, "..") ||
		strings.Contains(name, "@") || !zfsDatasetNameRE.MatchString(name) {
		return priv.Errorf(priv.CodeInvalidParams, "invalid dataset name")
	}
	return nil
}

func checkSnapshot(dataset, snapshot string) *priv.Error {
	if pe := checkDataset(dataset); pe != nil {
		return pe
	}
	if !zfsSnapshotNameRE.MatchString(snapshot) || strings.Contains(snapshot, "@") {
		return priv.Errorf(priv.CodeInvalidParams, "invalid snapshot name")
	}
	return nil
}

// execZFS is a variable so the handlers can be tested without ZFS on the machine.
var execZFS = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "zfs", args...).CombinedOutput()
}

// runZFS executes exactly one allow-listed zfs subcommand (the argv never contains a caller-supplied flag).
func runZFS(ctx context.Context, args ...string) (any, error) {
	cctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	out, err := execZFS(cctx, args...)
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "zfs %s failed: %s", args[0], strings.TrimSpace(string(out)))
	}
	return map[string]string{"output": strings.TrimSpace(string(out))}, nil
}
