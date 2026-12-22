package cli

import (
	"context"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
)

// abandonedAddJob is the clock's name for the sweep of abandoned adds.
const abandonedAddJob = "abandoned-add-sweep"

// abandonedAddEvery is how often the sweep runs. A component left by a closed
// Add a component page goes between storage.AddingTimeout and this much later.
const abandonedAddEvery = 5 * time.Minute

// addSweeper is the slice of the Storage Gateway the sweep uses.
type addSweeper interface {
	SweepAbandonedAdds(ctx context.Context) (int, error)
}

// abandonedAddSweepJob removes the components an Add a component page made and
// never finished (#3546, ADR-3546), with their endpoints, on the one server
// holding the job's lease (ADR-0419). A pass run twice is safe: a component the
// first pass removed is not found by the second.
func abandonedAddSweepJob(gw addSweeper, log *slog.Logger) clock.Job {
	return clock.Job{Name: abandonedAddJob, Every: abandonedAddEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		n, err := gw.SweepAbandonedAdds(ctx)
		if n > 0 {
			log.Info("removed components that were never finished being added", "facility", "housekeeping", "components", n)
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("the sweep of unfinished adds left some behind; it tries again next pass", "facility", "housekeeping", "error", err.Error())
		}
		return 0
	}}
}
