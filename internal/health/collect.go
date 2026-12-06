package health

import (
	"context"
	"errors"

	"github.com/serpis172/Yubeos/internal/storage"
)

// Observe reads the Disk Manager state the daemon already collects and turns it into observations. It never runs a
// command itself: the backend behind storage.Service decides (ZFS, plain volumes or the demo mock).
//
// A pool or dataset that cannot be listed is reported as an error, and the caller keeps the observations it did get:
// a transient `zpool list` failure must not resolve every alert on the machine.
func Observe(ctx context.Context, svc *storage.Service) ([]Observation, error) {
	if svc == nil {
		return nil, nil
	}
	var out []Observation
	pools, err := svc.Pools(ctx)
	if err != nil {
		return out, err
	}
	var errs []error
	for _, p := range pools {
		out = append(out, Observation{Kind: "pool", Subject: p.Name, Label: p.Name, Health: p.Health,
			CapacityPct: p.CapacityPct, Errors: p.Errors, Scan: p.Scan})
		datasets, err := svc.Datasets(ctx, p.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, d := range datasets {
			if d.Type != "filesystem" {
				continue // a volume has no mountpoint and no quota semantics the page can act on
			}
			out = append(out, Observation{Kind: "dataset", Subject: d.Name, Label: d.Name,
				CapacityPct: datasetCapacity(d)})
		}
	}
	disks, err := svc.Disks(ctx)
	if err != nil {
		errs = append(errs, err)
	} else {
		for _, d := range disks {
			label := d.Alias
			if label == "" {
				label = d.ID
			}
			var failed bool
			if d.SMARTPassed != nil {
				failed = !*d.SMARTPassed
			}
			out = append(out, Observation{Kind: "disk", Subject: d.ID, Label: label, SMARTFailed: failed,
				TemperatureC: d.TemperatureC})
		}
	}
	return out, errors.Join(errs...)
}

// datasetCapacity is used/quota when a quota is set, otherwise used/(used+avail). The ZFS usable space is not the
// pool's raw size, so this is the only number that matches what `zfs list` shows.
func datasetCapacity(d storage.Dataset) int {
	total := d.UsedBytes + d.AvailBytes
	if d.QuotaBytes > 0 {
		total = d.QuotaBytes
	}
	if total <= 0 {
		return 0
	}
	pct := int(float64(d.UsedBytes) / float64(total) * 100)
	if pct > 100 {
		pct = 100
	}
	return pct
}
