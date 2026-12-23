package bus

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// backlogStore serves the retention windows it is given and a backlog of rows
// per lane, deleting at most the limit per call, and records each call.
type backlogStore struct {
	windows   settings.RetentionSettings
	overrides []storage.TypeRetention
	backlog   map[string]int64
	fail      map[string]error
	calls     []pruneCall
	// The metric and property days the kept records' lane was asked for.
	keptDays [2]int
	// The metric partition roll: how often it ran, the cutoff each drop was
	// asked for, and an error each half answers with.
	ensured   int
	drops     []time.Time
	ensureErr error
	dropErr   error
	// The summarize pass: the drops asked for before each call it took, so
	// a test reads that it ran after the drop, and the error it answers with.
	summarized   []int
	summarizeErr error
	// The trend compaction's answer.
	trends   storage.TrendCompaction
	trendErr error
	// The time-in-state rollup's answer.
	states   storage.TrendCompaction
	stateErr error
	// The block fold's answer, and the fold each call asked for.
	blocks   storage.BlockCompaction
	blockErr error
	folds    []storage.BlockFold
	// The assistant namespace and the error its read answers with.
	assistant    settings.AssistantSettings
	assistantErr error
}

func (b *backlogStore) AssistantSettings(context.Context) (settings.AssistantSettings, error) {
	return b.assistant, b.assistantErr
}

// PruneAssistantConversations is the conversation lane of the same store,
// keyed "assistant_conversation".
func (b *backlogStore) PruneAssistantConversations(ctx context.Context, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, "assistant_conversation", before, limit)
}

// PruneEndedInstances is the ended table instance lane of the same store,
// keyed "table_instance".
func (b *backlogStore) PruneEndedInstances(ctx context.Context, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, "table_instance", before, limit)
}

// PruneKeptRecords is the kept records' lane of the same store, keyed
// "kept_record".
func (b *backlogStore) PruneKeptRecords(ctx context.Context, metricDays, propertyDays, limit int) (int64, error) {
	b.keptDays = [2]int{metricDays, propertyDays}
	return b.PruneSamples(ctx, "kept_record", time.Time{}, limit)
}

// CompactMetricBlocks records itself as a call on the lane "block", beside the
// trend compaction's, and answers with blocks.
func (b *backlogStore) CompactMetricBlocks(_ context.Context, f storage.BlockFold) (storage.BlockCompaction, error) {
	b.calls = append(b.calls, pruneCall{"block", time.Time{}, f.LaneDays})
	b.folds = append(b.folds, f)
	return b.blocks, b.blockErr
}

// CompactMetricTrends records itself as a call on the lane "compact", so a
// test reads where it ran among the prunes, and answers with trends.
func (b *backlogStore) CompactMetricTrends(_ context.Context, maxHours, laneDays int) (storage.TrendCompaction, error) {
	b.calls = append(b.calls, pruneCall{"compact", time.Time{}, laneDays})
	return b.trends, b.trendErr
}

// CompactPropertyStateTrends records itself as a call on the lane "state",
// and answers with states.
func (b *backlogStore) CompactPropertyStateTrends(_ context.Context, maxHours, laneDays int) (storage.TrendCompaction, error) {
	b.calls = append(b.calls, pruneCall{"state", time.Time{}, laneDays})
	return b.states, b.stateErr
}

// PrunePropertyStateTrends is the rollup lane of the same store, keyed
// "property_state_trend".
func (b *backlogStore) PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, "property_state_trend", before, limit)
}

// PruneCalcFoldHours is the kept fold hours' lane of the same store, keyed
// "calc_fold_hour".
func (b *backlogStore) PruneCalcFoldHours(ctx context.Context, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, "calc_fold_hour", before, limit)
}

// PruneMetricTrends is the trend lane of the same store, keyed "metric_trend".
func (b *backlogStore) PruneMetricTrends(ctx context.Context, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, "metric_trend", before, limit)
}

func (b *backlogStore) EnsureMetricPartitions(context.Context) ([]string, error) {
	b.ensured++
	if b.ensureErr != nil {
		return nil, b.ensureErr
	}
	return []string{"metric_p20990101"}, nil
}

func (b *backlogStore) DropMetricPartitions(_ context.Context, before time.Time) ([]string, error) {
	b.drops = append(b.drops, before)
	if b.dropErr != nil {
		return nil, b.dropErr
	}
	return []string{"metric_p20000101"}, nil
}

func (b *backlogStore) SummarizeMetricPartitions(context.Context) ([]string, error) {
	b.summarized = append(b.summarized, len(b.drops))
	if b.summarizeErr != nil {
		return nil, b.summarizeErr
	}
	return []string{"metric_p20000102"}, nil
}

type pruneCall struct {
	lane   string
	before time.Time
	limit  int
}

func (b *backlogStore) RetentionWindows(context.Context) (settings.RetentionSettings, error) {
	return b.windows, nil
}

func (b *backlogStore) RetentionOverrides(context.Context) ([]storage.TypeRetention, error) {
	return b.overrides, nil
}

// PruneSamplesOfType is a typed lane of the same store, keyed "<lane>#<type id>".
func (b *backlogStore) PruneSamplesOfType(ctx context.Context, lane, typeID string, _ int, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, lane+"#"+typeID, before, limit)
}

// PruneLogs is a log lane of the same store, keyed "<table>/<band>".
func (b *backlogStore) PruneLogs(ctx context.Context, table, band string, before time.Time, limit int) (int64, error) {
	return b.PruneSamples(ctx, table+"/"+band, before, limit)
}

func (b *backlogStore) PruneSamples(_ context.Context, lane string, before time.Time, limit int) (int64, error) {
	b.calls = append(b.calls, pruneCall{lane, before, limit})
	if err := b.fail[lane]; err != nil {
		return 0, err
	}
	n := min(b.backlog[lane], int64(limit))
	b.backlog[lane] -= n
	return n, nil
}

func defaultWindows() settings.RetentionSettings {
	return settings.RetentionSettings{MetricDays: 14, PropertyDays: 90, TrendDays: 730,
		DebugLogDays: 3, InfoLogDays: 14, WarningLogDays: 30, ErrorLogDays: 90}
}

// The pass prunes both log tables too (#417 PR 2), each severity band to its
// own window, through the same chunked loop as the sample lanes.
func TestARetentionPassPrunesEachLogBandToItsWindow(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"log_line/debug": 7, "outpost_log/error": 2}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := map[string]time.Time{}
	for _, c := range store.calls {
		cutoff[c.lane] = c.before
	}
	for _, table := range []string{"log_line", "outpost_log"} {
		for band, days := range map[string]int{"debug": 3, "info": 14, "warning": 30, "error": 90} {
			lane := table + "/" + band
			if want := now.AddDate(0, 0, -days); !cutoff[lane].Equal(want) {
				t.Errorf("%s cutoff %v, want %d days back", lane, cutoff[lane], days)
			}
		}
	}
	if rep.Deleted["log_line/debug"] != 7 || rep.Deleted["outpost_log/error"] != 2 {
		t.Errorf("report %+v, want 7 log_line debug and 2 outpost_log error lines removed", rep.Deleted)
	}
}

// TestARetentionPassPrunesEachLaneToItsWindow is #417's pass: each sample lane
// is pruned to its own window, counted back from now, and the pass reports
// what it removed.
func TestARetentionPassPrunesEachLaneToItsWindow(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 3, "property": 1}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := map[string]time.Time{}
	for _, c := range store.calls {
		cutoff[c.lane] = c.before
	}
	if want := now.AddDate(0, 0, -14); !cutoff["metric"].Equal(want) {
		t.Errorf("metric cutoff %v, want 14 days back (%v)", cutoff["metric"], want)
	}
	if want := now.AddDate(0, 0, -90); !cutoff["property"].Equal(want) {
		t.Errorf("property cutoff %v, want 90 days back (%v)", cutoff["property"], want)
	}
	if rep.Deleted["metric"] != 3 || rep.Deleted["property"] != 1 || len(rep.Behind) != 0 {
		t.Errorf("report %+v, want 3 metric and 1 property rows removed, nothing left behind", rep)
	}
}

// A backlog larger than one chunk drains chunk by chunk within the pass, and
// the pass stops at the first short chunk: there is nothing more to find.
func TestARetentionPassDrainsABacklogInChunks(t *testing.T) {
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 25}}
	rep, err := retentionPass(context.Background(), store, time.Now(), 10, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var metric []int
	for _, c := range store.calls {
		if c.lane == "metric" {
			metric = append(metric, c.limit)
		}
	}
	if len(metric) != 3 || rep.Deleted["metric"] != 25 {
		t.Fatalf("metric calls %v deleting %d, want three chunks of 10 deleting 25", metric, rep.Deleted["metric"])
	}
}

// A pass is bounded: a backlog beyond its chunk budget stops at the budget,
// names the lane still behind, and the next pass carries on.
func TestARetentionPassIsBoundedAndSaysWhatIsLeft(t *testing.T) {
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 1000}}
	rep, err := retentionPass(context.Background(), store, time.Now(), 10, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted["metric"] != 50 || len(rep.Behind) != 1 || rep.Behind[0] != "metric" {
		t.Fatalf("report %+v, want 50 metric rows removed and metric named as behind", rep)
	}
	if rep, err = retentionPass(context.Background(), store, time.Now(), 10, 5, 0); err != nil || rep.Deleted["metric"] != 50 {
		t.Fatalf("the next pass removed %d (err %v), want it to carry on with 50", rep.Deleted["metric"], err)
	}
}

// One lane failing does not stop the other: the pass prunes what it can and
// returns the failure for the loop to log.
func TestARetentionPassPrunesTheOtherLaneWhenOneFails(t *testing.T) {
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"property": 4},
		fail: map[string]error{"metric": errors.New("boom")}}
	rep, err := retentionPass(context.Background(), store, time.Now(), 10, 5, 0)
	if err == nil {
		t.Fatal("a failed metric prune returned no error")
	}
	if rep.Deleted["property"] != 4 {
		t.Fatalf("property removed %d, want 4 despite the metric failure", rep.Deleted["property"])
	}
	if len(rep.Behind) != 1 || rep.Behind[0] != "metric" {
		t.Fatalf("behind %v, want the failed metric lane, so the next pass comes in a minute", rep.Behind)
	}
}

// stallStore stalls the metric lane until its context ends, as a chunk that
// outlives its deadline would.
type stallStore struct{ backlogStore }

func (s *stallStore) PruneSamples(ctx context.Context, lane string, before time.Time, limit int) (int64, error) {
	if lane == "metric" {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return s.backlogStore.PruneSamples(ctx, lane, before, limit)
}

// Each lane has a deadline of its own: a metric lane that runs out of time is
// behind, and the property lane still gets its own time rather than starting
// on an expired context.
func TestARetentionLaneThatRunsOutOfTimeIsBehindAndTheOtherStillPrunes(t *testing.T) {
	store := &stallStore{backlogStore{windows: defaultWindows(), backlog: map[string]int64{"property": 3}}}
	rep, err := retentionPass(context.Background(), store, time.Now(), 10, 5, 20*time.Millisecond)
	if err == nil {
		t.Fatal("a lane past its deadline returned no error")
	}
	if len(rep.Behind) != 1 || rep.Behind[0] != "metric" || rep.Deleted["property"] != 3 {
		t.Fatalf("report %+v, want metric behind and 3 property rows removed", rep)
	}
}

// A window outside the settings' range (stored past the validator, say by hand
// in the database) prunes nothing on its lane: a cutoff a billion days back
// overflows the timestamp encoding and would reach the database as a date every
// row is older than. The pass refuses the lane and says so.
func TestARetentionPassRefusesAWindowOutOfRange(t *testing.T) {
	w := defaultWindows()
	w.MetricDays = 999999999
	store := &backlogStore{windows: w, backlog: map[string]int64{"metric": 10, "property": 2}}
	rep, err := retentionPass(context.Background(), store, time.Now(), 10, 5, 0)
	if err == nil {
		t.Fatal("an out-of-range window returned no error")
	}
	for _, c := range store.calls {
		if c.lane == "metric" {
			t.Fatalf("the metric lane was pruned with cutoff %v, want it refused", c.before)
		}
	}
	if rep.Deleted["property"] != 2 {
		t.Fatalf("property removed %d, want 2: the other lane still prunes", rep.Deleted["property"])
	}
}

// The pass runs hourly while it keeps up, since its last, short chunk can walk
// much of a table once BRIN ranges widen (#420 ends that), and comes back within
// a minute while a lane is behind, so a backlog still drains at the chunk
// budget's pace rather than an hour's.
func TestTheRetentionPassComesBackSoonerWhileBehind(t *testing.T) {
	if got := nextRetentionWait(retentionReport{}); got != time.Hour {
		t.Errorf("a pass that kept up waits %v, want an hour", got)
	}
	if got := nextRetentionWait(retentionReport{Behind: []string{"metric"}}); got != time.Minute {
		t.Errorf("a pass that left metric behind waits %v, want a minute", got)
	}
}

// A type with a window of its own (#417, PR 3) gets a lane of its own, pruned
// to that window; the lane's own prune skips it (storage's job, held there).
func TestARetentionPassPrunesATypeByItsOwnWindow(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(),
		overrides: []storage.TypeRetention{{Lane: "metric", TypeID: "t-1", TypeName: "tcp-connect-time", Days: 3},
			{Lane: "property", TypeID: "t-2", TypeName: "endpoint-reachable", Days: 365}},
		backlog: map[string]int64{"metric#t-1": 4}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := map[string]time.Time{}
	for _, c := range store.calls {
		cutoff[c.lane] = c.before
	}
	if want := now.AddDate(0, 0, -3); !cutoff["metric#t-1"].Equal(want) {
		t.Errorf("tcp-connect-time cutoff %v, want 3 days back", cutoff["metric#t-1"])
	}
	if want := now.AddDate(0, 0, -365); !cutoff["property#t-2"].Equal(want) {
		t.Errorf("endpoint-reachable cutoff %v, want 365 days back", cutoff["property#t-2"])
	}
	if rep.Deleted["metric/tcp-connect-time"] != 4 {
		t.Errorf("report %+v, want 4 tcp-connect-time rows under metric/tcp-connect-time", rep.Deleted)
	}
}

// Each pass rolls the metric table's days (#420, #1527) before it prunes: the
// partitions ahead made, and the days wholly past the metric window
// dropped, the cutoff the metric lane's own. A roll that fails is reported,
// and every lane is still pruned.
func TestRetentionPassRollsTheMetricDays(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}}
	rep, err := retentionPass(context.Background(), store, now, 10, 5, 0)
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if store.ensured != 1 || len(store.drops) != 1 || !store.drops[0].Equal(now.AddDate(0, 0, -14)) {
		t.Errorf("roll: ensured %d, drops %v; want one of each, dropping before %v", store.ensured, store.drops, now.AddDate(0, 0, -14))
	}
	if len(rep.Created) != 1 || len(rep.Dropped) != 1 {
		t.Errorf("report: created %v, dropped %v; want what the roll said", rep.Created, rep.Dropped)
	}

	failing := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 3},
		ensureErr: errors.New("lock timeout"), dropErr: errors.New("lock timeout")}
	rep, err = retentionPass(context.Background(), failing, now, 10, 5, 0)
	if err == nil {
		t.Fatal("a failed roll: no error, want it reported")
	}
	if rep.Deleted["metric"] != 3 {
		t.Errorf("a failed roll: metric lane deleted %d, want its 3 still pruned", rep.Deleted["metric"])
	}
	// The drop is the only path out of a day no longer type holds (#1957), so
	// a failed one is retried at the catch-up cadence, not an hour on.
	if got := nextRetentionWait(rep); got != sampleRetentionCatchUp {
		t.Errorf("a failed drop: next pass in %v, want the catch-up %v", got, sampleRetentionCatchUp)
	}
}

// After the roll, each pass summarizes the finished days' block range indexes
// (#1929): after the drop, so no day about to go is summarized; even when the
// roll failed; and a summarize that fails is counted among the pass's
// failures while every lane is still pruned.
func TestRetentionPassSummarizesTheFinishedDaysAfterTheDrop(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}}
	rep, err := retentionPass(context.Background(), store, now, 10, 5, 0)
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(store.summarized) != 1 || store.summarized[0] != 1 {
		t.Errorf("summarize: drops before each call %v, want one call after the one drop", store.summarized)
	}
	if len(rep.Summarized) != 1 {
		t.Errorf("report: summarized %v, want what the summarize said", rep.Summarized)
	}

	rolled := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}, dropErr: errors.New("lock timeout")}
	if _, err := retentionPass(context.Background(), rolled, now, 10, 5, 0); err == nil {
		t.Fatal("a failed drop: no error, want it reported")
	}
	if len(rolled.summarized) != 1 {
		t.Errorf("a failed drop: summarize ran %d times, want it still run once", len(rolled.summarized))
	}

	failing := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 3},
		summarizeErr: errors.New("summarize metric_p20261028: lock timeout")}
	rep, err = retentionPass(context.Background(), failing, now, 10, 5, 0)
	if err == nil || !strings.Contains(err.Error(), "summarize metric partitions") {
		t.Fatalf("a failed summarize: error %v, want it reported", err)
	}
	if rep.Failures != 1 {
		t.Errorf("a failed summarize: %d failures, want 1", rep.Failures)
	}
	if rep.Deleted["metric"] != 3 {
		t.Errorf("a failed summarize: metric lane deleted %d, want its 3 still pruned", rep.Deleted["metric"])
	}
}

// An outpost override (#1350) moves outpost_log's band and only outpost_log's: with the
// outpost debug window at 1 day, outpost_log/debug is cut 1 day back while
// log_line/debug keeps the shared 3, and an unset band follows the shared
// window on both tables.
func TestARetentionPassPrunesOutpostLogsByTheirOverride(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	w := defaultWindows()
	w.OutpostDebugLogDays = 1
	store := &backlogStore{windows: w, backlog: map[string]int64{}}
	if _, err := retentionPass(context.Background(), store, now, 100, 10, 0); err != nil {
		t.Fatal(err)
	}
	cutoff := map[string]time.Time{}
	for _, c := range store.calls {
		cutoff[c.lane] = c.before
	}
	for lane, days := range map[string]int{"outpost_log/debug": 1, "log_line/debug": 3, "outpost_log/info": 14, "log_line/info": 14, "outpost_log/error": 90} {
		if want := now.AddDate(0, 0, -days); !cutoff[lane].Equal(want) {
			t.Errorf("%s cutoff %v, want %d days back", lane, cutoff[lane], days)
		}
	}
}

// An outpost override stored out of range (past the settings validator) is
// refused like any window, not read as "follow the shared band".
func TestARetentionPassRefusesAOutpostOverrideOutOfRange(t *testing.T) {
	w := defaultWindows()
	w.OutpostErrorLogDays = settings.RetentionMaxDays + 1
	store := &backlogStore{windows: w, backlog: map[string]int64{}}
	_, err := retentionPass(context.Background(), store, time.Now(), 100, 10, 0)
	if err == nil {
		t.Fatal("pass took an outpost override past the ceiling, want it refused")
	}
	for _, c := range store.calls {
		if c.lane == "outpost_log/error" {
			t.Errorf("outpost_log/error pruned with an out-of-range override")
		}
	}
}

// Each pass closes the hours past the horizon into trends before it prunes
// anything (#1276), with the metric lane's window, and prunes the trends to the
// trend window. A compaction left behind, or failed, brings the next pass in a
// minute; the lanes are still pruned.
func TestRetentionPassCompactsTrendsBeforeItPrunes(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 3, "metric_trend": 2}}
	rep, err := retentionPass(context.Background(), store, now, 10, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.calls) == 0 || store.calls[0].lane != "compact" || store.calls[0].limit != 14 {
		t.Fatalf("calls %+v, want the compaction first, with the metric window of 14 days", store.calls)
	}
	var trendCut time.Time
	for _, c := range store.calls {
		if c.lane == "metric_trend" {
			trendCut = c.before
		}
	}
	if !trendCut.Equal(now.AddDate(0, 0, -730)) || rep.Deleted["metric_trend"] != 2 {
		t.Errorf("trend lane cut %v deleting %d, want 730 days back deleting 2", trendCut, rep.Deleted["metric_trend"])
	}
	if nextRetentionWait(rep) != sampleRetentionEvery {
		t.Errorf("a pass that kept up waits %v", nextRetentionWait(rep))
	}

	behind := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}, trends: storage.TrendCompaction{Hours: 48, Behind: true}}
	if rep, _ = retentionPass(context.Background(), behind, now, 10, 5, 0); nextRetentionWait(rep) != sampleRetentionCatchUp {
		t.Errorf("a compaction left behind waits %v, want the catch-up", nextRetentionWait(rep))
	}
	failed := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 1}, trendErr: errors.New("a write outlasted the drain")}
	rep, err = retentionPass(context.Background(), failed, now, 10, 5, 0)
	if err == nil || rep.Deleted["metric"] != 1 || nextRetentionWait(rep) != sampleRetentionCatchUp {
		t.Errorf("a failed compaction: err %v, metric deleted %d, wait %v; want reported, pruned, and a pass in a minute",
			err, rep.Deleted["metric"], nextRetentionWait(rep))
	}
}

// Each pass folds the closed days into blocks right after the trend
// compaction, whose marks it rides (#1528), with the metric lane's window and
// a bounded number of days. A fold left behind, or failed, brings the next
// pass in a minute; the lanes are still pruned.
func TestRetentionPassFoldsBlocksAfterTrends(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 3}}
	if _, err := retentionPass(context.Background(), store, now, 10, 5, 0); err != nil {
		t.Fatal(err)
	}
	if len(store.calls) < 2 || store.calls[0].lane != "compact" || store.calls[1].lane != "block" {
		t.Fatalf("calls %+v, want the trend compaction and then the block fold, before any prune", store.calls)
	}
	if f := store.folds[0]; f.LaneDays != 14 || f.MaxDays != blockCompactDays {
		t.Errorf("fold %+v, want the metric window of 14 days and %d days a pass", f, blockCompactDays)
	}

	behind := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}, blocks: storage.BlockCompaction{Days: 2, Behind: true}}
	if rep, _ := retentionPass(context.Background(), behind, now, 10, 5, 0); nextRetentionWait(rep) != sampleRetentionCatchUp {
		t.Errorf("a fold left behind waits %v, want the catch-up", nextRetentionWait(rep))
	}
	failed := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"metric": 1}, blockErr: errors.New("a block differs from its raw rows")}
	rep, err := retentionPass(context.Background(), failed, now, 10, 5, 0)
	if err == nil || rep.Deleted["metric"] != 1 || nextRetentionWait(rep) != sampleRetentionCatchUp {
		t.Errorf("a failed fold: err %v, metric deleted %d, wait %v; want reported, pruned, and a pass in a minute",
			err, rep.Deleted["metric"], nextRetentionWait(rep))
	}
}

// Stored omnibot conversations are pruned by assistant.conversation_days
// (#2113), and a failed read of that namespace loses only their lane.
func TestARetentionPassPrunesConversationsToTheirOwnWindow(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), assistant: settings.AssistantSettings{ConversationDays: 30},
		backlog: map[string]int64{"assistant_conversation": 3}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted["assistant_conversation"] != 3 {
		t.Fatalf("deleted %v, want the three idle conversations", rep.Deleted)
	}
	for _, c := range store.calls {
		if c.lane == "assistant_conversation" && !c.before.Equal(now.AddDate(0, 0, -30)) {
			t.Fatalf("conversation cutoff %v, want 30 days back", c.before)
		}
	}

	store = &backlogStore{windows: defaultWindows(), assistantErr: errors.New("boom"),
		backlog: map[string]int64{"assistant_conversation": 3, "log_line/debug": 2}}
	rep, err = retentionPass(context.Background(), store, now, 100, 10, 0)
	if err == nil || !strings.Contains(err.Error(), "assistant") {
		t.Fatalf("a failed assistant read = %v, want it reported", err)
	}
	if rep.Deleted["assistant_conversation"] != 0 || rep.Deleted["log_line/debug"] != 2 {
		t.Fatalf("deleted %v, want the conversations skipped and the other lanes pruned", rep.Deleted)
	}
}

// Ended table instances (#2887, ADR-2877 point 7) are pruned by the same
// pass, to the longer of the metric and property windows, so a row's series
// is never dropped before either lane's window has passed over its samples.
func TestARetentionPassPrunesEndedTableInstances(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	w := defaultWindows()
	w.MetricDays, w.PropertyDays = 30, 90
	store := &backlogStore{windows: w, backlog: map[string]int64{"table_instance": 4}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted["table_instance"] != 4 {
		t.Fatalf("deleted %v, want the four ended instances", rep.Deleted)
	}
	for _, c := range store.calls {
		if c.lane == "table_instance" && !c.before.Equal(now.AddDate(0, 0, -90)) {
			t.Fatalf("ended instance cutoff %v, want the longer window, 90 days back", c.before)
		}
	}
}

// What services kept under records no longer reported (#3820) goes after every
// lane that takes a record's rows, each kind to its own window.
func TestARetentionPassPrunesKeptRecordsAfterTheirRows(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	w := defaultWindows()
	w.MetricDays, w.PropertyDays, w.TrendDays, w.ErrorLogDays = 30, 90, 60, 200
	store := &backlogStore{windows: w, backlog: map[string]int64{"kept_record": 4}}
	rep, err := retentionPass(context.Background(), store, now, 100, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted["kept_record"] != 4 {
		t.Fatalf("deleted %v, want the four", rep.Deleted)
	}
	at := slices.IndexFunc(store.calls, func(c pruneCall) bool { return c.lane == "kept_record" })
	if at < 0 || store.keptDays != [2]int{30, 90} {
		t.Fatalf("the kept records' windows are %v, want 30 days for metrics and 90 for properties", store.keptDays)
	}
	for _, c := range store.calls[at:] {
		if c.lane == "property" || strings.HasPrefix(c.lane, "log_line/") {
			t.Errorf("%s was pruned after the kept records", c.lane)
		}
	}
}

// Each pass closes the property transitions' hours into the time-in-state
// rollup (#3169) with the property window, before any lane is pruned, and
// prunes the rollup to the trend window. A rollup left behind, or failed,
// brings the next pass in a minute and is named behind.
func TestRetentionPassCompactsPropertyStatesBeforeItPrunes(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	store := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{"property_state_trend": 4}}
	rep, err := retentionPass(context.Background(), store, now, 10, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	state, firstPrune, cut := -1, -1, time.Time{}
	for i, c := range store.calls {
		switch {
		case c.lane == "state":
			state = i
			if c.limit != 90 {
				t.Errorf("the rollup compacted with a %d-day window, want the property window of 90", c.limit)
			}
		case c.lane == "property_state_trend":
			cut = c.before
		}
		if firstPrune < 0 && !c.before.IsZero() {
			firstPrune = i
		}
	}
	if state < 0 || firstPrune < state {
		t.Errorf("calls %+v, want the rollup compacted before the first prune", store.calls)
	}
	if !cut.Equal(now.AddDate(0, 0, -730)) || rep.Deleted["property_state_trend"] != 4 {
		t.Errorf("rollup lane cut %v deleting %d, want 730 days back deleting 4", cut, rep.Deleted["property_state_trend"])
	}
	if !rep.StatesCompacted || nextRetentionWait(rep) != sampleRetentionEvery {
		t.Errorf("a pass that kept up: %+v waits %v", rep, nextRetentionWait(rep))
	}

	behind := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}, states: storage.TrendCompaction{Hours: 48, Behind: true}}
	if rep, _ = retentionPass(context.Background(), behind, now, 10, 5, 0); nextRetentionWait(rep) != sampleRetentionCatchUp {
		t.Errorf("a rollup left behind waits %v, want the catch-up", nextRetentionWait(rep))
	}
	failed := &backlogStore{windows: defaultWindows(), backlog: map[string]int64{}, stateErr: errors.New("an insert outlasted the drain")}
	rep, err = retentionPass(context.Background(), failed, now, 10, 5, 0)
	if err == nil || !strings.Contains(err.Error(), "compact property state trends") || !slices.Contains(rep.Behind, stateCompactionLane) {
		t.Errorf("a failed rollup: %v, behind %v; want it reported and named behind", err, rep.Behind)
	}
}
