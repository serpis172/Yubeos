package privd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func callDataset(t *testing.T, h Handler, body any) (any, error) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return h(context.Background(), priv.Meta{}, raw)
}

func TestDatasetCreateRebuildsAFixedArgv(t *testing.T) {
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	var got []string
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		got = append([]string{}, args...)
		return []byte(""), nil
	}
	if _, err := callDataset(t, datasetCreate, datasetCreateParams{Pool: "tank", Name: "media", QuotaBytes: 1 << 30, Compression: "zstd"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"create", "-o", "compression=zstd", "-o", "quota=1073741824", "tank/media"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %q, want %q", got, want)
	}

	// Hostile intent is refused before zfs runs.
	got = nil
	for _, body := range []any{
		datasetCreateParams{Pool: "tank", Name: "../etc", Compression: "lz4"},
		datasetCreateParams{Pool: "tank", Name: "media@snap", Compression: "lz4"},
		datasetCreateParams{Pool: "tank", Name: "media", Compression: "lz4", QuotaBytes: -1},
		datasetCreateParams{Pool: "tank", Name: "media", Compression: "inherit"},
		datasetCreateParams{Pool: "-tank", Name: "media", Compression: "lz4"},
	} {
		if _, err := callDataset(t, datasetCreate, body); err == nil {
			t.Errorf("%+v was accepted", body)
		}
	}
	if len(got) != 0 {
		t.Fatalf("zfs ran for an invalid request: %q", got)
	}
}

func TestDatasetSetRunsOneCommandPerProperty(t *testing.T) {
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	var calls [][]string
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{}, args...))
		return nil, nil
	}
	q := int64(0)
	c := "zstd"
	if _, err := callDataset(t, datasetSet, datasetSetParams{Dataset: "tank/media", QuotaBytes: &q, Compression: &c}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(calls[0], " ") != "set quota=none tank/media" || strings.Join(calls[1], " ") != "set compression=zstd tank/media" {
		t.Fatalf("argv = %v", calls)
	}
	if _, err := callDataset(t, datasetSet, datasetSetParams{Dataset: "tank/../x", QuotaBytes: &q}); err == nil {
		t.Fatal("an invalid dataset was accepted")
	}
}

func TestSnapshotMethodsValidateNames(t *testing.T) {
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	var got []string
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		got = append([]string{}, args...)
		return nil, nil
	}
	if _, err := callDataset(t, snapshotCreate, snapshotParams{Dataset: "tank/media", Snapshot: "manual-1"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "snapshot tank/media@manual-1" {
		t.Fatalf("argv = %q", got)
	}
	for _, body := range []any{
		snapshotParams{Dataset: "tank/media", Snapshot: "../x"},
		snapshotParams{Dataset: "tank/media", Snapshot: "a@b"},
		snapshotParams{Dataset: "tank/../x", Snapshot: "s"},
	} {
		if _, err := callDataset(t, snapshotDestroy, body); err == nil {
			t.Errorf("%+v was accepted", body)
		}
	}

	// A prune is bounded and the rollback never gets -r.
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		got = append([]string{}, args...)
		return nil, nil
	}
	if _, err := callDataset(t, snapshotRollback, snapshotParams{Dataset: "tank/media", Snapshot: "s1"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "rollback tank/media@s1" {
		t.Fatalf("rollback argv = %q", got)
	}
	if _, err := callDataset(t, snapshotPrune, snapshotPruneParams{Dataset: "tank/media"}); err == nil {
		t.Fatal("an empty prune was accepted")
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = "s" + strings.Repeat("x", 1)
	}
	if _, err := callDataset(t, snapshotPrune, snapshotPruneParams{Dataset: "tank/media", Snapshots: many}); err == nil {
		t.Fatal("a prune of 201 snapshots was accepted")
	}
}

func TestZFSFailuresBecomeHelperErrors(t *testing.T) {
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		return []byte("cannot destroy 'tank/media': filesystem is busy"), errors.New("exit 1")
	}
	_, err := callDataset(t, datasetDestroy, datasetDestroyParams{Dataset: "tank/media"})
	var pe *priv.Error
	if err == nil || !asPrivError(err, &pe) || pe.Code != priv.CodeInternal || !strings.Contains(pe.Message, "busy") {
		t.Fatalf("error = %v", err)
	}
}
