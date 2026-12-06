package health

import (
	"context"
	"log/slog"
	"time"
)

// DefaultInterval is how often the daemon re-evaluates the rules. Five minutes is fine for a NAS: a failing disk or
// a full pool does not become healthy again between two polls, and the state machine absorbs the rest.
const DefaultInterval = 5 * time.Minute

// Runner polls the collector in the daemon. A failure is logged and the next tick tries again; nothing is cached, so
// a collector that recovers produces a correct snapshot without a restart.
type Runner struct {
	Svc     *Service
	Collect func(context.Context) ([]Observation, error)
	Every   time.Duration
	Log     *slog.Logger
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Run evaluates once immediately and then on every tick until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) {
	every := r.Every
	if every <= 0 {
		every = DefaultInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	r.once(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.once(ctx)
		}
	}
}

func (r *Runner) once(ctx context.Context) {
	if r.Svc == nil || r.Collect == nil {
		return
	}
	obs, err := r.Collect(ctx)
	if err != nil {
		r.log().Warn("health collector failed", "err", err)
		// A partial snapshot is still useful: Evaluate ignores what is missing, so a pool whose disks could not be
		// read does not silently resolve its alerts.
		if len(obs) == 0 {
			return
		}
	}
	res, err := r.Svc.Sync(ctx, obs)
	if err != nil {
		r.log().Warn("health evaluation failed", "err", err)
		return
	}
	if res.Opened > 0 || res.Resolved > 0 {
		r.log().Info("alerts updated", "opened", res.Opened, "resolved", res.Resolved, "notified", res.Notified)
	}
}
