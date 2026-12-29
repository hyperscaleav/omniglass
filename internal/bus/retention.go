package bus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The sample retention pass (#417): how often it runs, how long one pass may
// take, and how much one pass removes. A pass deletes a lane in chunks of
// sampleRetentionChunk rows, each its own short statement, and stops after
// sampleRetentionMaxChunks so a first pass over a large backlog cannot hold the
// database for long.
//
// A pass that kept up runs again in sampleRetentionEvery. Its last chunk comes
// back short, and finding that out reads every page the ts BRIN cannot rule out;
// once vacuum frees pruned pages and ingest reuses them, those ranges widen
// toward the whole table and never narrow, until ts partitioning (#420) drops
// whole partitions instead. So the steady state runs rarely. A pass that left a
// lane behind runs again in sampleRetentionCatchUp, so a backlog drains at up to
// 200,000 rows a lane a minute rather than an hour.
const (
	sampleRetentionEvery     = time.Hour
	sampleRetentionCatchUp   = time.Minute
	sampleRetentionTimeout   = 5 * time.Minute // a lane's deadline within a pass
	sampleRetentionChunk     = 5000
	sampleRetentionMaxChunks = 40
	// trendCompactHours is how many hours one pass closes into trends
	// (#1276): an upgrade's backlog of a month of samples closes in a pass a
	// minute over about half an hour, and a pass that kept up closes one.
	trendCompactHours = 48
	// blockCompactDays is how many UTC days one pass folds into blocks
	// (#1528): the trend compaction's 48 hours, so the folds keep pace.
	blockCompactDays = 2
)

// stateCompactionLane names the time-in-state rollup's compaction (#3169)
// among the lanes a pass reports behind.
const stateCompactionLane = "property_state_trend compaction"

// nextRetentionWait is how long the loop waits after a pass: an hour when the
// pass kept up, a minute while a lane is behind.
func nextRetentionWait(rep retentionReport) time.Duration {
	if len(rep.Behind) > 0 {
		return sampleRetentionCatchUp
	}
	return sampleRetentionEvery
}

// retentionStore is what a retention pass reads and prunes through.
type retentionStore interface {
	RetentionWindows(ctx context.Context) (settings.RetentionSettings, error)
	PruneSamples(ctx context.Context, lane string, before time.Time, limit int) (int64, error)
	PruneLogs(ctx context.Context, table, band string, before time.Time, limit int) (int64, error)
	RetentionOverrides(ctx context.Context) ([]storage.TypeRetention, error)
	PruneSamplesOfType(ctx context.Context, lane, typeID string, days int, before time.Time, limit int) (int64, error)
	EnsureMetricPartitions(ctx context.Context) ([]string, error)
	DropMetricPartitions(ctx context.Context, before time.Time) ([]string, error)
	SummarizeMetricPartitions(ctx context.Context) ([]string, error)
	CompactMetricTrends(ctx context.Context, maxHours, laneDays int) (storage.TrendCompaction, error)
	PruneMetricTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	CompactPropertyStateTrends(ctx context.Context, maxHours, laneDays int) (storage.TrendCompaction, error)
	PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneCalcFoldHours(ctx context.Context, before time.Time, limit int) (int64, error)
	CompactMetricBlocks(ctx context.Context, f storage.BlockFold) (storage.BlockCompaction, error)
	AssistantSettings(ctx context.Context) (settings.AssistantSettings, error)
	PruneAssistantConversations(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneEndedInstances(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneRecords(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneUnmatchedRecords(ctx context.Context, before time.Time, limit int) (int64, error)
}

// retentionLane is one thing a pass prunes to one window: a sample lane, or a
// log table's severity band.
type retentionLane struct {
	name  string
	days  int
	prune func(ctx context.Context, before time.Time, limit int) (int64, error)
}

// retentionLanes is every lane a pass prunes, in order: the metric and property
// samples, the ended table instances (#2887), each type with a window of its
// own (#417, named <lane>/<type>; the lane's own prune skips it), then each
// log table's bands
// (logline.RetentionBands), least severe first: log_line by the shared band
// window, outpost_log by the outpost override where an admin set one (#1350),
// then the stored omnibot conversations by conversationDays (#2113), left out
// when it is zero (its settings read failed).
func retentionLanes(store retentionStore, w settings.RetentionSettings, overrides []storage.TypeRetention, conversationDays int) []retentionLane {
	lanes := []retentionLane{}
	for _, l := range []struct {
		name string
		days int
	}{{"metric", w.MetricDays}, {"property", w.PropertyDays}} {
		lanes = append(lanes, retentionLane{l.name, l.days, func(ctx context.Context, before time.Time, limit int) (int64, error) {
			return store.PruneSamples(ctx, l.name, before, limit)
		}})
	}
	// The ended table instances (#2887), to the longer of the metric and
	// property windows: a row and its series go once both lanes' windows
	// have passed over its samples (PruneEndedInstances waits on the raw
	// ones; trend hours and blocks go with the series).
	lanes = append(lanes, retentionLane{"table_instance", max(w.MetricDays, w.PropertyDays), store.PruneEndedInstances})
	// The hourly trends, to the trend window (#1276).
	lanes = append(lanes, retentionLane{"metric_trend", w.TrendDays, store.PruneMetricTrends})
	// The hourly time-in-state rollup, to the same window (#3169).
	lanes = append(lanes, retentionLane{"property_state_trend", w.TrendDays, store.PrunePropertyStateTrends})
	// The kept calc fold hours (#3103), to the longest window any fold could
	// reach: no tier is kept longer, so no fold reads an hour past it.
	reach := max(w.MetricDays, w.PropertyDays, w.TrendDays)
	for _, o := range overrides {
		reach = max(reach, o.Days)
	}
	lanes = append(lanes, retentionLane{"calc_fold_hour", reach, store.PruneCalcFoldHours})
	for _, o := range overrides {
		lanes = append(lanes, retentionLane{o.Lane + "/" + o.TypeName, o.Days, func(ctx context.Context, before time.Time, limit int) (int64, error) {
			return store.PruneSamplesOfType(ctx, o.Lane, o.TypeID, o.Days, before, limit)
		}})
	}
	for _, table := range []string{"log_line", "outpost_log"} {
		for _, band := range logline.RetentionBands() {
			days := w.LogDays(band)
			if table == "outpost_log" {
				days = w.OutpostLogDays(band) // an outpost override when set (#1350)
			}
			lanes = append(lanes, retentionLane{table + "/" + band, days, func(ctx context.Context, before time.Time, limit int) (int64, error) {
				return store.PruneLogs(ctx, table, band, before, limit)
			}})
		}
	}
	// The unmatched records not heard for their time to live (#3773). Ahead of
	// the record lane, whose window is longer.
	lanes = append(lanes, retentionLane{"unmatched_record", w.UnmatchedRecordDays, store.PruneUnmatchedRecords})
	// The records no link ever named, not heard for as long as their values
	// are kept, with all they sent.
	lanes = append(lanes, retentionLane{"record", max(w.MetricDays, w.PropertyDays), store.PruneRecords})
	if conversationDays != 0 {
		lanes = append(lanes, retentionLane{"assistant_conversation", conversationDays, store.PruneAssistantConversations})
	}
	return lanes
}

// retentionReport is what one pass removed per lane, and the lanes it left
// with more to remove when it reached its chunk budget.
type retentionReport struct {
	Deleted map[string]int64
	Behind  []string
	// Created and Dropped are the metric partitions the pass's roll made
	// and the days it dropped whole (#420, #1527); Summarized the finished
	// days whose block range indexes it summarized (#1929).
	Created, Dropped, Summarized []string
	// Trends is what the pass's trend compaction did (#1276).
	Trends storage.TrendCompaction
	// Blocks is what the pass's block fold did (#1528).
	Blocks storage.BlockCompaction
	// States is what the pass's time-in-state rollup did (#3169), and
	// StatesCompacted says it ran, which it does only on a property window
	// in range.
	States          storage.TrendCompaction
	StatesCompacted bool
	// Compacted says the pass ran both compactions, which it does only on a
	// metric window in range, MetricDays that window; Failures counts the
	// steps that returned an error, each one of the joined errors (#1629).
	Compacted  bool
	MetricDays int
	Failures   int
	// Duration is the pass's wall time, stamped by the loop that times it.
	Duration time.Duration
}

// retentionPass prunes each lane to its window once (retentionLanes): the metric
// lane to metric_days, the property lane to property_days, each log table's band
// to its log window, each counted back from now.
// A lane is deleted chunk by chunk until a chunk comes back short (nothing more
// to find) or the pass has spent maxChunks on it, each lane under a deadline of
// its own (laneTimeout, none when zero), so a slow lane never starts the next on
// an expired context. A lane that fails, its deadline included, is reported and
// named behind, so the next pass comes in a minute; the other lanes are still
// pruned. A lane whose window is out of range (stored past the settings
// validator) is refused, not pruned: its cutoff could overflow the timestamp
// encoding and match every row. It holds no clock and no database of its own,
// so it is tested with neither.
func retentionPass(ctx context.Context, store retentionStore, now time.Time, chunk, maxChunks int, laneTimeout time.Duration) (retentionReport, error) {
	rep := retentionReport{Deleted: map[string]int64{}}
	bounded := func() (context.Context, context.CancelFunc) {
		if laneTimeout > 0 {
			return context.WithTimeout(ctx, laneTimeout)
		}
		return context.WithCancel(ctx)
	}
	wctx, done := bounded()
	w, err := store.RetentionWindows(wctx)
	done()
	if err != nil {
		rep.Failures = 1
		return rep, err
	}
	var errs []error
	// The metric table's roll (#420, #1527): the next days' partitions made,
	// then each day wholly past the metric window (and past every longer
	// window of a type it holds a sample of) dropped. The lanes' chunked prune
	// works only inside a day a longer type holds (#1957), so the drop is the
	// only way out of every other day: a failed one is retried at the
	// catch-up cadence.
	pctx, pdone := bounded()
	created, err := store.EnsureMetricPartitions(pctx)
	rep.Created = created
	if err != nil {
		errs = append(errs, fmt.Errorf("roll metric partitions: %w", err))
	}
	if w.MetricDays > 0 && w.MetricDays <= settings.RetentionMaxDays {
		dropped, err := store.DropMetricPartitions(pctx, now.AddDate(0, 0, -w.MetricDays))
		rep.Dropped = dropped
		if err != nil {
			errs = append(errs, fmt.Errorf("drop metric partitions: %w", err))
			rep.Behind = append(rep.Behind, "metric partition drop")
		}
	}
	pdone()
	// Each finished day left (#1929), on a deadline of its own so a slow
	// roll does not starve it, and after the drop so no day about to go is
	// summarized: a day that fails is named and the rest still summarized.
	sctx, sdone := bounded()
	rep.Summarized, err = store.SummarizeMetricPartitions(sctx)
	sdone()
	if err != nil {
		errs = append(errs, fmt.Errorf("summarize metric partitions: %w", err))
	}
	// The hours past the late-data horizon close into trends (#1276) before
	// any prune, which never removes a sample of an hour still open.
	if w.MetricDays > 0 && w.MetricDays <= settings.RetentionMaxDays {
		rep.Compacted, rep.MetricDays = true, w.MetricDays
		cctx, cdone := bounded()
		trends, err := store.CompactMetricTrends(cctx, trendCompactHours, w.MetricDays)
		cdone()
		rep.Trends = trends
		if err != nil {
			errs = append(errs, fmt.Errorf("compact metric trends: %w", err))
			rep.Behind = append(rep.Behind, "metric_trend compaction")
		} else if trends.Behind {
			rep.Behind = append(rep.Behind, "metric_trend compaction")
		}
		// The days whose every hour the trends have closed fold into blocks
		// (#1528), on the trend compaction's marks.
		bctx, bdone := bounded()
		blocks, err := store.CompactMetricBlocks(bctx, storage.BlockFold{MaxDays: blockCompactDays, LaneDays: w.MetricDays})
		bdone()
		rep.Blocks = blocks
		if err != nil {
			errs = append(errs, fmt.Errorf("compact metric blocks: %w", err))
			rep.Behind = append(rep.Behind, "metric_block compaction")
		} else if blocks.Behind {
			rep.Behind = append(rep.Behind, "metric_block compaction")
		}
	}
	// The property transitions' hours past the horizon close into the
	// time-in-state rollup (#3169) before any prune: the property lane's
	// prune never passes what it has closed.
	if w.PropertyDays > 0 && w.PropertyDays <= settings.RetentionMaxDays {
		rep.StatesCompacted = true
		sctx, sdone := bounded()
		states, err := store.CompactPropertyStateTrends(sctx, trendCompactHours, w.PropertyDays)
		sdone()
		rep.States = states
		if err != nil {
			errs = append(errs, fmt.Errorf("compact property state trends: %w", err))
			rep.Behind = append(rep.Behind, stateCompactionLane)
		} else if states.Behind {
			rep.Behind = append(rep.Behind, stateCompactionLane)
		}
	}
	// The types with windows of their own. A failed read loses only their own
	// lanes this pass: the lane prunes skip them regardless (storage holds that).
	octx, odone := bounded()
	overrides, err := store.RetentionOverrides(octx)
	odone()
	if err != nil {
		errs = append(errs, fmt.Errorf("read type retention overrides: %w", err))
	}
	// The omnibot conversations' window. A failed read loses only their lane.
	actx, adone := bounded()
	assistant, err := store.AssistantSettings(actx)
	adone()
	if err != nil {
		errs = append(errs, fmt.Errorf("read assistant settings: %w", err))
	}
	for _, lane := range retentionLanes(store, w, overrides, assistant.ConversationDays) {
		if lane.days <= 0 || lane.days > settings.RetentionMaxDays {
			errs = append(errs, fmt.Errorf("prune %s: a window of %d days is outside 1 to %d; not pruned", lane.name, lane.days, settings.RetentionMaxDays))
			continue
		}
		before := now.AddDate(0, 0, -lane.days)
		lctx, done := bounded()
		for i := 0; ; i++ {
			if i == maxChunks {
				rep.Behind = append(rep.Behind, lane.name)
				break
			}
			n, err := lane.prune(lctx, before, chunk)
			rep.Deleted[lane.name] += n
			if err != nil {
				errs = append(errs, fmt.Errorf("prune %s: %w", lane.name, err))
				rep.Behind = append(rep.Behind, lane.name)
				break
			}
			if n < int64(chunk) {
				break
			}
		}
		done()
	}
	rep.Failures = len(errs)
	return rep, errors.Join(errs...)
}

// sampleRetentionJob is the clock's name for the sample retention pass.
const sampleRetentionJob = "sample-retention"

// startSampleRetention puts the sample retention pass (#417) on the clock
// (ADR-0419): it runs on whichever server holds the job's lease, once when
// first due and again after nextRetentionWait. A failed pass is logged and
// retried at the next; a sample kept a little longer only costs its row, and
// a pass run twice (a lease lost mid-pass, a lost bucket) prunes nothing twice.
func (s *Server) startSampleRetention() error {
	// The lanes the last recorded pass flagged behind, so a lane that stops
	// being reported is written 0 (#1673). Seeded from the stored flags each
	// time this server takes the lease, so a restart, or a pass another server
	// ran meanwhile, is not forgotten.
	var flagged []string
	var seededUnder uint64
	return s.clock.Register(clock.Job{Name: sampleRetentionJob, Every: sampleRetentionEvery, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		if f.Token != seededUnder {
			flagged = nil
			if r, ok := s.store.(behindReader); ok {
				flagged = seedFlaggedLanes(ctx, r, s.platformComponentID, sampleRetentionTimeout)
			}
			seededUnder = f.Token
		}
		start := time.Now()
		rep, err := retentionPass(ctx, s.store, start, sampleRetentionChunk, sampleRetentionMaxChunks, sampleRetentionTimeout)
		rep.Duration = time.Since(start)
		// What the pass did is told to the process's log and as log lines
		// on the server's platform component (#1708); a pass cut short by
		// shutdown or a lost lease is not a failure.
		if ctx.Err() != nil {
			err = nil
		}
		tellHousekeeping(ctx, s.store, s.platformComponentID, retentionNotes(rep, err), time.Now(), sampleRetentionTimeout)
		// The pass's figures land on the server's platform component
		// (#1629); a failed write loses one pass's points, logged.
		if err := recordRetention(ctx, s.store, s.platformComponentID, rep, flagged, time.Now(), sampleRetentionTimeout); err != nil && ctx.Err() == nil {
			slog.Warn("retention figures not recorded", "facility", "retention", "error", err.Error())
			flagged = slices.Compact(slices.Sorted(slices.Values(append(flagged, rep.Behind...))))
		} else {
			flagged = slices.Clone(rep.Behind)
		}
		return nextRetentionWait(rep)
	}})
}

// behindReader is the store half seedFlaggedLanes needs.
type behindReader interface {
	PlatformMetricInstancesAt(ctx context.Context, componentID, key string, value float64) ([]string, error)
}

// seedFlaggedLanes is the lanes whose newest stored retention-behind reads 1
// on component, the loop's starting set (#1673): a restart must not forget a
// lane flagged before it, or one that then stops reporting keeps its alarm. A
// failed read, or no component, seeds none, logged.
func seedFlaggedLanes(ctx context.Context, store behindReader, component string, timeout time.Duration) []string {
	if component == "" {
		return nil
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	lanes, err := store.PlatformMetricInstancesAt(ctx, component, writerclass.RetentionBehind, 1)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("retention behind flags not read", "facility", "retention", "error", err.Error())
		}
		return nil
	}
	return lanes
}
