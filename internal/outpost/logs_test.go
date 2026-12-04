package outpost

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"
)

// TestLogSinkCapturesAndDrains proves the sink buffers every record (with its
// bound and inline attrs) and that drain clears the buffer.
func TestLogSinkCapturesAndDrains(t *testing.T) {
	t.Parallel()
	sink := newLogSink(slog.NewTextHandler(io.Discard, nil))
	logger := slog.New(sink).With("outpost", "site-a")

	logger.Info("worklist pulled", "facility", "collection", "tasks", 3)
	logger.Warn("task skipped", "facility", "collection", "task", "t-icmp")

	recs := sink.drain()
	if len(recs) != 2 {
		t.Fatalf("drain returned %d records, want 2", len(recs))
	}
	if recs[0].message != "worklist pulled" || recs[0].severity != "info" {
		t.Fatalf("record 0 = %+v, want info/worklist pulled", recs[0])
	}
	if recs[0].attrs["outpost"] != "site-a" || recs[0].attrs["facility"] != "collection" {
		t.Fatalf("record 0 attrs = %v, want bound outpost + inline facility", recs[0].attrs)
	}
	if recs[1].severity != "warning" {
		t.Fatalf("record 1 severity = %q, want warning", recs[1].severity)
	}

	// A second drain is empty: the buffer cleared.
	if again := sink.drain(); len(again) != 0 {
		t.Fatalf("second drain returned %d records, want 0", len(again))
	}
}

// TestSelfLogEventMapping proves the pure mapping: reserved source/facility lift
// into the LogLine columns, the rest ride the attributes JSON, and severity
// carries through.
func TestSelfLogEventMapping(t *testing.T) {
	t.Parallel()
	recs := []capturedLog{{
		severity: "warning",
		message:  "task skipped",
		attrs:    map[string]any{"source": "collection", "facility": "outpost", "task": "t-icmp", "outpost": "site-a"},
	}}
	ev := selfLogBatch("site-a", recs)
	if ev == nil || len(ev.GetLogs()) != 1 {
		t.Fatalf("selfLogBatch = %+v, want one log line", ev)
	}
	l := ev.GetLogs()[0]
	if ev.GetOutpostId() != "site-a" {
		t.Fatalf("outpost id = %q, want site-a", ev.GetOutpostId())
	}
	if l.GetMessage() != "task skipped" || l.GetSeverity() != "warning" {
		t.Fatalf("line = %q/%q, want task skipped/warning", l.GetMessage(), l.GetSeverity())
	}
	if l.GetSource() != "collection" || l.GetFacility() != "outpost" {
		t.Fatalf("source/facility = %q/%q, want collection/outpost (lifted from attrs)", l.GetSource(), l.GetFacility())
	}
	var rest map[string]any
	if err := json.Unmarshal(l.GetAttributes(), &rest); err != nil {
		t.Fatalf("attributes not JSON: %v", err)
	}
	if _, ok := rest["source"]; ok {
		t.Fatalf("source leaked into attributes: %v", rest)
	}
	if rest["task"] != "t-icmp" || rest["outpost"] != "site-a" {
		t.Fatalf("attributes = %v, want task + outpost retained", rest)
	}
}

// TestSelfLogEventDefaultsAndEmpty proves source defaults to "outpost" when unset and
// that an empty record set ships nothing.
func TestSelfLogEventDefaultsAndEmpty(t *testing.T) {
	t.Parallel()
	if ev := selfLogBatch("site-a", nil); ev != nil {
		t.Fatalf("selfLogBatch(nil) = %+v, want nil (nothing to ship)", ev)
	}
	ev := selfLogBatch("site-a", []capturedLog{{severity: "info", message: "connected to bus", attrs: map[string]any{"url": "nats://x"}}})
	l := ev.GetLogs()[0]
	if l.GetSource() != "outpost" {
		t.Fatalf("source = %q, want default outpost", l.GetSource())
	}
	if l.GetFacility() != "" {
		t.Fatalf("facility = %q, want empty", l.GetFacility())
	}
}

// deepOutpostWork stands in for arbitrary outpost code far from the run loop: it holds
// no logger and takes none, it just calls the package-level slog. The self-log
// lane must still carry what it emits.
func deepOutpostWork() {
	slog.Warn("probe capability missing", "facility", "collection", "probe", "icmp")
}

// TestSelfLogsAreOutpostWide is the emitter contract: once the run loop installs the
// sink as the process default, outpost code anywhere emits self-logs through the
// package-level slog with no logger threaded to it.
func TestSelfLogsAreOutpostWide(t *testing.T) {
	// Serial: it swaps the slog default to read the self-log the probe writes through the package-level logger.
	sink := newLogSink(slog.NewTextHandler(io.Discard, nil))
	restore := slog.Default()
	slog.SetDefault(slog.New(sink).With("outpost", "site-a"))
	defer slog.SetDefault(restore)

	deepOutpostWork()

	recs := sink.drain()
	if len(recs) != 1 {
		t.Fatalf("drain returned %d records, want 1 from package-level slog", len(recs))
	}
	if recs[0].message != "probe capability missing" || recs[0].severity != "warning" {
		t.Fatalf("record = %+v, want warning/probe capability missing", recs[0])
	}
	// The run loop's bound attrs still ride along, so the line is attributable.
	if recs[0].attrs["outpost"] != "site-a" || recs[0].attrs["probe"] != "icmp" {
		t.Fatalf("attrs = %v, want bound outpost + inline probe", recs[0].attrs)
	}
}

// TestLogSinkBoundsBuffer proves the buffer cannot grow without bound: once every
// outpost slog call buffers, a chatty outpost between ticks (or a publish that never
// drains) would otherwise leak. The newest records win and the drain leads with an
// honest overflow line rather than silently losing the count.
func TestLogSinkBoundsBuffer(t *testing.T) {
	t.Parallel()
	sink := newLogSink(slog.NewTextHandler(io.Discard, nil))
	logger := slog.New(sink)
	for i := 0; i < maxBufferedLogs+10; i++ {
		logger.Info("chatty", "i", i)
	}

	recs := sink.drain()
	if len(recs) != maxBufferedLogs+1 {
		t.Fatalf("drain returned %d records, want the cap plus one overflow line", len(recs))
	}
	notice := recs[0]
	if notice.severity != "warning" || notice.attrs["dropped"] != 10 {
		t.Fatalf("overflow notice = %+v, want warning with dropped=10", notice)
	}
	// The oldest were dropped, so the retained window ends at the newest record.
	// slog carries an int attr as int64, which is what rides the attributes JSON.
	if recs[len(recs)-1].attrs["i"] != int64(maxBufferedLogs+9) {
		t.Fatalf("newest retained = %v, want the last emitted record", recs[len(recs)-1].attrs["i"])
	}
}

func TestSeverityOf(t *testing.T) {
	t.Parallel()
	cases := []struct {
		level slog.Level
		want  string
	}{
		{slog.LevelDebug, "debug"},
		{slog.LevelInfo, "info"},
		{slog.LevelWarn, "warning"},
		{slog.LevelError, "error"},
	}
	for _, c := range cases {
		if got := severityOf(c.level); got != c.want {
			t.Fatalf("severityOf(%v) = %q, want %q", c.level, got, c.want)
		}
	}
}

// TestLogSinkAsksForEarlyDrain is the #3131 regression: a busy outpost writes
// more than the cap between housekeeping drains, so the sink must ask the run
// loop to drain before the cap, and a consumer that answers loses nothing.
func TestLogSinkAsksForEarlyDrain(t *testing.T) {
	t.Parallel()
	sink := newLogSink(slog.NewTextHandler(io.Discard, nil))
	logger := slog.New(sink)
	total := 5 * maxBufferedLogs
	shipped, dropped := 0, 0
	for i := 0; i < total; i++ {
		logger.Info("chatty", "i", i)
		select {
		case <-sink.flushRequests():
			recs, d := sink.drainCounted()
			shipped += len(recs)
			dropped += d
		default:
		}
	}
	recs, d := sink.drainCounted()
	shipped += len(recs)
	dropped += d
	if dropped != 0 || shipped != total {
		t.Fatalf("shipped %d dropped %d of %d, want every line shipped", shipped, dropped, total)
	}
}

// TestLogSinkNoDrainStillCounts keeps the backstop honest: with no consumer the
// cap still bounds memory and the loss is counted.
func TestLogSinkNoDrainStillCounts(t *testing.T) {
	t.Parallel()
	sink := newLogSink(slog.NewTextHandler(io.Discard, nil))
	logger := slog.New(sink)
	for i := 0; i < 3*maxBufferedLogs; i++ {
		logger.Info("chatty")
	}
	recs, d := sink.drainCounted()
	if d != 2*maxBufferedLogs || len(recs) != maxBufferedLogs+1 {
		t.Fatalf("dropped %d kept %d, want %d dropped and the cap plus a notice kept", d, len(recs), 2*maxBufferedLogs)
	}
}
