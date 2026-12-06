package bus

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// The upgrade drain (#3300). A release before the ack-after-commit ingest
// path persisted OG_TELEMETRY, a JetStream work-queue stream that captured
// every outpost's telemetry publish. This release lands a batch from a core
// request instead, but an upgraded install still holds that stream, and left
// alone it would keep capturing the same subject: the stream answers each
// request with its own PubAck before the server's real answer, which an
// outpost reads as a failed landing, and the batches it held at the upgrade
// would never land. So the boot, before it opens the request subscription,
// (a) moves the stream off every subject a publisher uses, keeping what it
// stores, (b) lands the stored batches through the lanes' own landing code
// (each is idempotent on its batch id through the receipt, so a batch the old
// release had already landed is not landed twice), and (c) deletes the stream
// and its durables once it is empty. JetStream stays enabled in this release
// only for this drain.

// legacyTelemetrySubject is the subject space the drained stream is moved to:
// one nothing publishes on, so a stream that outlives its drain captures
// nothing. A stream's subjects can be changed while it holds messages, and
// the messages keep the subject they were stored under, which is all its
// durables filter on.
const legacyTelemetrySubject = "og.v1.legacy-telemetry.>"

// legacyDrainWait bounds the whole drain: past it the boot goes on with the
// stream retired but not yet empty, and the next boot resumes it.
var legacyDrainWait = 30 * time.Minute

// legacyDrainHook is a test seam: called with the server's client URL once the
// stream is off its subjects and before its batches land, so a test can
// connect a client to a server that has not finished booting.
var legacyDrainHook func(clientURL string)

// legacyDrainPoll is how often the drain looks at what the stream still holds.
var legacyDrainPoll = 200 * time.Millisecond

// jetStreamForced makes a server run JetStream whatever its store holds; a test
// sets it (export_test.go) to leave a stream behind as the old release did.
var jetStreamForced bool

// legacyStreamDirs is the directory of the telemetry stream an earlier
// release left under storeDir, one per account that holds it. The store dir is
// a path, never a pattern: it is walked with os.ReadDir and os.Stat, so a name
// with a bracket, star or question mark in it reads as itself (a glob would read
// it as syntax, find nothing and strand the stream's batches). An empty storeDir
// or one with no JetStream directory holds none; a directory that exists and
// cannot be read is an error, never read as empty.
func legacyStreamDirs(storeDir string) ([]string, error) {
	if storeDir == "" {
		return nil, nil
	}
	accounts, err := os.ReadDir(filepath.Join(storeDir, "jetstream"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, a := range accounts {
		d := filepath.Join(storeDir, "jetstream", a.Name(), "streams", telemetryStream)
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			dirs = append(dirs, d)
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return dirs, err
		}
	}
	return dirs, nil
}

// holdsLegacyStream is whether the JetStream store under storeDir holds the
// telemetry stream an earlier release left: the stream's directory under any
// account. JetStream runs only for a store that does, and a store the drain
// has emptied (it deletes the stream, directory and all) runs none the next
// boot. An empty storeDir holds nothing. A store that cannot be read is logged
// and read as holding the stream: JetStream then runs and the drain finds out,
// where reading it as empty would strand the batches in silence.
func holdsLegacyStream(storeDir string) bool {
	dirs, err := legacyStreamDirs(storeDir)
	if err != nil {
		slog.Error("the bus store cannot be read for a telemetry stream from an earlier release", "facility", "ingest", "store", storeDir, "error", err.Error())
		return true
	}
	return len(dirs) > 0
}

// legacyStreamHoldsMessages is whether any of the streams in dirs has bytes in
// a message block (msgs/*.blk): a stream that holds batches the drain has not
// landed. A stream with no blocks, or empty ones, holds none. A block that
// cannot be read counts as holding messages.
func legacyStreamHoldsMessages(dirs []string) bool {
	for _, d := range dirs {
		blocks, err := os.ReadDir(filepath.Join(d, "msgs"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		for _, b := range blocks {
			if !strings.HasSuffix(b.Name(), ".blk") {
				continue
			}
			if fi, err := b.Info(); err != nil || fi.Size() > 0 {
				return true
			}
		}
	}
	return false
}

// drainLegacyTelemetry runs the drain, under the cluster-wide lock when the
// store has one. A member that runs no JetStream has no stream to drain. The
// lock stays for a deployment of several servers on one database: each one
// has its own store, so each may hold a stream of its own, and the lock keeps
// their landings from overlapping.
func (s *Server) drainLegacyTelemetry() error {
	if !s.jetStream {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), legacyDrainWait)
	defer cancel()
	js, err := jetstream.New(s.nc)
	if err != nil {
		return err
	}
	run := func() error { return s.drainLegacyStream(ctx, js) }
	if l, ok := s.store.(interface {
		WithLegacyTelemetryDrainLock(ctx context.Context, fn func() error) error
	}); ok {
		return l.WithLegacyTelemetryDrainLock(ctx, run)
	}
	return run()
}

func (s *Server) drainLegacyStream(ctx context.Context, js jetstream.JetStream) error {
	stream, err := js.Stream(ctx, telemetryStream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("bus: read the legacy telemetry stream: %w", err)
	}
	// A stored batch with no Nats-Msg-Id is keyed under the stream's creation
	// epoch and its sequence (batchID), as the release that stored it keyed it.
	s.streamEpoch = stream.CachedInfo().Created.UTC().Format(time.RFC3339Nano)
	held := stream.CachedInfo().State.Msgs
	slog.Warn("a telemetry stream from an earlier release holds batches: landing them, then deleting it", "facility", "ingest", "stream", telemetryStream, "held", held)

	// (a) Off every subject a publisher uses, before anything else: from here
	// a request reaches the server's own subscription alone.
	cfg := stream.CachedInfo().Config
	if !slices.Equal(cfg.Subjects, []string{legacyTelemetrySubject}) || cfg.SubjectTransform != nil {
		cfg.Subjects = []string{legacyTelemetrySubject}
		cfg.SubjectTransform = nil
		updated, err := js.UpdateStream(ctx, cfg)
		if err != nil {
			return fmt.Errorf("bus: retire the legacy telemetry stream's subjects: %w", err)
		}
		stream = updated
	}

	if legacyDrainHook != nil {
		legacyDrainHook(s.ClientURL())
	}

	// (b) Land what it holds, on one durable (one batch in flight, so an
	// outpost's batches land in the order they were stored).
	if err := s.consumeLegacy(ctx, stream); err != nil {
		s.stopLanes()
		return err
	}
	emptied := waitStreamEmpty(ctx, stream)
	s.stopLanes()
	if !emptied {
		slog.Error("the earlier release's telemetry stream is not empty yet: its batches stay in it and the next boot resumes landing them", "facility", "ingest", "stream", telemetryStream)
		return nil
	}

	// (c) Empty: delete it, its durables with it.
	dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer dcancel()
	if err := js.DeleteStream(dctx, telemetryStream); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		return fmt.Errorf("bus: delete the legacy telemetry stream: %w", err)
	}
	slog.Info("the earlier release's telemetry stream is drained and deleted", "facility", "ingest", "stream", telemetryStream, "landed", held)
	return nil
}

// legacyDrainDurable is the one durable the drain lands the stream's batches
// on.
const legacyDrainDurable = "og-legacy-drain"

// consumeLegacy replaces the stream's durables with one that takes every
// stored batch, and starts its pull loop. The old durables are by partition,
// and a batch can sit under a partition no durable serves any more (a count
// that shrank, a durable deleted); one durable over the whole stream, one
// batch in flight, lands every stored batch in the order the stream stored it,
// so an outpost's batches still land in order. A batch delivered but not acked
// on a deleted durable is delivered again on this one.
func (s *Server) consumeLegacy(ctx context.Context, stream jetstream.Stream) error {
	names := stream.ConsumerNames(ctx)
	var durables []string
	for name := range names.Name() {
		durables = append(durables, name)
	}
	if err := names.Err(); err != nil {
		return fmt.Errorf("bus: list the legacy telemetry durables: %w", err)
	}
	for _, name := range durables {
		if name == legacyDrainDurable {
			continue
		}
		if err := stream.DeleteConsumer(ctx, name); err != nil {
			return fmt.Errorf("bus: delete legacy durable %s: %w", name, err)
		}
	}
	cons, err := stream.CreateOrUpdateConsumer(ctx, laneConfig(legacyDrainDurable, nil))
	if err != nil {
		return fmt.Errorf("bus: legacy drain durable: %w", err)
	}
	return s.consume(legacyDrainDurable, cons)
}

// waitStreamEmpty polls until the stream holds no message (a work queue
// deletes each on its ack), or ctx ends.
func waitStreamEmpty(ctx context.Context, stream jetstream.Stream) bool {
	tick := time.NewTicker(legacyDrainPoll)
	defer tick.Stop()
	for {
		if info, err := stream.Info(ctx); err == nil && info.State.Msgs == 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}
