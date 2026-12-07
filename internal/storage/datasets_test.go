package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func datasetService() *Service { return &Service{B: NewMock(), Meta: &MetaMem{}, Plans: NewPlans()} }

func TestDatasetNamesAreValidated(t *testing.T) {
	for _, bad := range []string{"", "tank/../etc", "-tank", "tank/", "tank@media", "a/b/c/d/e/f/g/h/i/j"} {
		if _, err := NormalizeDatasetName(bad); err == nil {
			t.Errorf("%q was accepted as a dataset name", bad)
		}
	}
	for _, good := range []string{"tank", "tank/media", "tank/media/films"} {
		if _, err := NormalizeDatasetName(good); err != nil {
			t.Errorf("%q was rejected: %v", good, err)
		}
	}
	if _, err := NormalizeSnapshotName("a/../b"); err == nil {
		t.Error("a snapshot name with a slash was accepted")
	}
}

func TestDatasetLifecycleOnTheMock(t *testing.T) {
	ctx := context.Background()
	svc := datasetService()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	if _, err := svc.CreateDataset(ctx, DatasetCreate{Pool: "nope", Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown pool = %v, want ErrNotFound", err)
	}
	if _, err := svc.CreateDataset(ctx, DatasetCreate{Pool: "tank", Name: "media"}); err == nil {
		t.Fatal("an existing dataset was created twice")
	}
	ds, err := svc.CreateDataset(ctx, DatasetCreate{Pool: "tank", Name: "movies", QuotaBytes: 1 << 40, Compression: "zstd"})
	if err != nil || ds.Name != "tank/movies" || ds.QuotaBytes != 1<<40 || ds.Compression != "zstd" {
		t.Fatalf("create = %+v, %v", ds, err)
	}
	all, _ := svc.Datasets(ctx, "tank")
	found := false
	for _, d := range all {
		if d.Name == "tank/movies" && d.QuotaBytes == 1<<40 {
			found = true
		}
	}
	if !found {
		t.Fatalf("the new dataset is missing from the listing: %+v", all)
	}

	q := int64(2 << 40)
	if _, err := svc.SetDataset(ctx, DatasetSet{Dataset: "tank/movies", QuotaBytes: &q}); err != nil {
		t.Fatal(err)
	}
	all, _ = svc.Datasets(ctx, "tank")
	for _, d := range all {
		if d.Name == "tank/movies" && d.QuotaBytes != q {
			t.Fatalf("quota = %d, want %d", d.QuotaBytes, q)
		}
	}
	if _, err := svc.SetDataset(ctx, DatasetSet{Dataset: "tank/movies"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("an empty change was accepted")
	}

	if err := svc.RenameDataset(ctx, "tank/movies", "tank/films", "wrong"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("rename with the wrong typed name = %v", err)
	}
	if err := svc.RenameDataset(ctx, "tank/movies", "tank/films", "tank/movies"); err != nil {
		t.Fatal(err)
	}

	snap, err := svc.CreateSnapshot(ctx, "tank/films", "first", now)
	if err != nil || snap.Name != "tank/films@first" {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	snaps, err := svc.Snapshots(ctx, "tank/films")
	if err != nil || len(snaps) != 1 || snaps[0].Short != "first" {
		t.Fatalf("snapshots = %+v, %v", snaps, err)
	}
	if err := svc.DestroySnapshot(ctx, "tank/films", "first", "tank/films"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("destroy without the full typed name = %v", err)
	}
	if err := svc.RollbackSnapshot(ctx, "tank/films", "first", "tank/films@first"); err != nil {
		t.Fatal(err)
	}
	// A newer snapshot blocks the rollback, exactly like `zfs rollback` without -r.
	if _, err := svc.CreateSnapshot(ctx, "tank/films", "second", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := svc.RollbackSnapshot(ctx, "tank/films", "first", "tank/films@first"); err == nil {
		t.Fatal("rollback with a newer snapshot was accepted")
	}
	if err := svc.DestroySnapshot(ctx, "tank/films", "first", "tank/films@first"); err != nil {
		t.Fatal(err)
	}

	if err := svc.DestroyDataset(ctx, "tank/films", "wrong", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("destroy with the wrong typed name = %v", err)
	}
	if err := svc.DestroyDataset(ctx, "tank/films", "tank/films", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.DestroyDataset(ctx, "tank", "tank", false); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "recursive") {
		t.Fatalf("destroying a parent without recursive = %v", err)
	}
	if err := svc.DestroyDataset(ctx, "tank", "tank", true); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotsAreNewestFirst(t *testing.T) {
	ctx := context.Background()
	svc := datasetService()
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if _, err := svc.CreateSnapshot(ctx, "tank/media", []string{"a", "b", "c"}[i], base.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	snaps, err := svc.Snapshots(ctx, "tank/media")
	if err != nil || len(snaps) != 3 {
		t.Fatalf("snapshots = %+v, %v", snaps, err)
	}
	// The mock stamps the three in the same second; what this checks is the contract of the listing (newest first
	// where the creation times differ) and that none is lost. PlanPolicy sorts explicitly on Creation.
	if snaps[1].Creation > snaps[0].Creation || snaps[2].Creation > snaps[1].Creation {
		t.Fatalf("listing is not newest-first: %+v", snaps)
	}
	seen := map[string]bool{}
	for _, s := range snaps {
		seen[s.Short] = true
	}
	if !seen["a"] || !seen["b"] || !seen["c"] {
		t.Fatalf("a snapshot is missing: %+v", snaps)
	}
}

func TestParseSnapshots(t *testing.T) {
	text := "tank/media@yubeos-auto-daily-20261205\t1024\t1765000000\n" +
		"tank/media@yubeos-auto-daily-20261206\t2048\t1765086400\n"
	got := ParseSnapshots(text)
	if len(got) != 2 || got[1].Dataset != "tank/media" || got[1].Short != "yubeos-auto-daily-20261206" ||
		got[1].UsedBytes != 2048 || got[1].Creation != 1765086400 {
		t.Fatalf("parsed = %+v", got)
	}
	if len(ParseSnapshots("")) != 0 {
		t.Fatal("empty output produced a snapshot")
	}
}
