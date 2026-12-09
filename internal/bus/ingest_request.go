package bus

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// The ingest path (#3300, ADR-3300). An outpost sends each telemetry batch as
// a core NATS request on its own telemetry subject, and a server in the
// control-plane queue group lands it and replies only after the Postgres
// commit: the reply is the outpost's word that the batch is stored, so it
// keeps the batch until then, and a server killed before its commit loses
// nothing. Landing is the one function the JetStream lanes used
// (handleTelemetry), so what a batch lands as, and the loss it is counted
// under, are unchanged; this file replaces how a batch arrives and is
// answered.
//
// Each server lands at most ingestSlots batches at once, a pool sized under
// the database pool and capped at the lanes' default of four. A request that finds the pool full is
// answered busy at once, never queued, so the outposts back off and the
// backlog waits in their spools, not in the server's memory.

// maxRequestAttempts bounds how many times an outpost may be told a batch's
// landing failed before the server stops it: past it the batch is recorded
// abandoned and acked, so one batch that can never land does not hold every
// batch behind it (an outpost has one in flight). The outpost counts only
// the replies that said a landing failed (not a busy server, a lost reply or
// a dead one, or a database that is away, which is answered busy), so an outage loses nothing.
const maxRequestAttempts = 100

// landSlot takes a landing slot without waiting, or reports the pool full.
func (s *Server) landSlot() (release func(), ok bool) {
	select {
	case s.landSlots <- struct{}{}:
		return func() { <-s.landSlots }, true
	default:
		return nil, false
	}
}

// awaitLandSlot takes a landing slot, waiting for one until ctx ends.
func (s *Server) awaitLandSlot(ctx context.Context) (release func(), err error) {
	select {
	case s.landSlots <- struct{}{}:
		return func() { <-s.landSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// DefaultIngestSlots is the most batches a server lands at once, and the
// landing pool's size when the database pool's is not known: what the lanes it
// replaced ran by default.
const DefaultIngestSlots = 4

// ingestSlots is the landing pool's size: the database pool less one
// connection, never under one and never over DefaultIngestSlots (#3302). Each
// landing holds a connection for as long as it runs, so a larger pool would
// only queue on the database pool, and the spare connection keeps the rest of
// the server (worklist pulls, sweeps, the API) from starving behind a full
// intake; the cap keeps a larger database pool from being handed to landings,
// which would take most of it from them. The pool is per process, so servers
// on one database each size their own.
func ingestSlots(dbPool int) int {
	if dbPool <= 0 {
		return DefaultIngestSlots
	}
	return min(max(dbPool-1, 1), DefaultIngestSlots)
}

// IngestSlots is how many batches the server lands at once.
func (s *Server) IngestSlots() int { return cap(s.landSlots) }

// IngestBusy is how many requests the server has answered busy.
func (s *Server) IngestBusy() int64 { return s.busyReplies.Load() }

// subscribeTelemetry takes every outpost's telemetry requests in the
// control-plane queue group, so one server lands each.
func (s *Server) subscribeTelemetry() (*nats.Subscription, error) {
	sub, err := s.nc.QueueSubscribe(collection.TelemetryWildcard, controlPlaneQueue, s.onTelemetryRequest)
	if err != nil {
		return nil, fmt.Errorf("bus: subscribe telemetry: %w", err)
	}
	return sub, nil
}

// onTelemetryRequest takes one outpost's batch. The subscription callback never
// lands: the callbacks of one subscription run one at a time, so a landing
// here would serialize every outpost; it takes a slot and hands the batch to a
// goroutine, or answers busy.
func (s *Server) onTelemetryRequest(msg *nats.Msg) {
	outpost := collection.OutpostFromSubject(msg.Subject)
	// Confused-deputy guard, as the worklist's: msg.Reply is the outpost's to
	// name, and the reply is sent by the server's full-permission client, so
	// it is honored only inside the outpost's own inbox. A request with no
	// reply to honor cannot be acked, and the outpost would keep and resend
	// the batch, so it is dropped unread.
	if msg.Reply == "" || !strings.HasPrefix(msg.Reply, collection.InboxPrefix(outpost)+".") {
		slog.Warn("telemetry request dropped: no reply inside the outpost's own inbox", "facility", "ingest", "outpost", outpost)
		return
	}
	respond := func(word string) error { return msg.Respond([]byte(word)) }
	if msg.Header.Get(jetstream.MsgIDHeader) == "" {
		// No id, no receipt, so a retry could land twice: refused for good.
		slog.Warn("telemetry request refused: it carries no batch id", "facility", "ingest", "outpost", outpost)
		_ = respond(collection.AckRefused)
		return
	}
	// The server takes no data from an outpost on a version it does not work
	// with (#3403): paused, so the outpost holds the batch until the two run
	// compatible versions, and nothing is lost or saved wrongly.
	if reason := collection.ReleaseRefusal(s.release, msg.Header.Get(collection.ReleaseHeader)); reason != "" {
		s.warnRelease(outpost, reason)
		_ = respond(collection.AckPaused)
		return
	}
	release, ok, closed := s.takeLanding()
	if closed {
		// Told to stop: the outpost sends it to a server that is up, and the
		// stop is no failure of the batch to count.
		_ = respond(collection.AckBusy)
		return
	}
	if !ok {
		s.busyReplies.Add(1)
		slog.Debug("telemetry request answered busy, every landing slot is taken", "facility", "ingest", "outpost", outpost)
		_ = respond(collection.AckBusy)
		return
	}
	go func() {
		defer s.landWG.Done()
		start := time.Now()
		am := newAckMsg(msg.Subject, msg.Data, msg.Header, attemptOf(msg.Header), respond)
		s.handleTelemetry(am)
		am.finish()
		s.landBusy.observe(time.Since(start))
		release()
	}()
}

// takeLanding takes a landing slot and counts the landing in flight, as one
// step under landMu, or reports the server closed to landings. The close and
// the count are ordered by the same lock, so the wait for the landings
// (waitLandings) never begins while one is being counted.
func (s *Server) takeLanding() (release func(), ok, closed bool) {
	s.landMu.Lock()
	defer s.landMu.Unlock()
	if landTakeHook != nil {
		landTakeHook()
	}
	if s.landClosed {
		return nil, false, true
	}
	release, ok = s.landSlot()
	if !ok {
		return nil, false, false
	}
	s.landWG.Add(1)
	return release, true, false
}

// closeLandings stops the server taking landings; those counted so far are
// the ones waitLandings waits for.
func (s *Server) closeLandings() {
	s.landMu.Lock()
	s.landClosed = true
	s.landMu.Unlock()
}

// landTakeHook is a test seam: run inside takeLanding's lock, where a landing
// is about to be counted.
var landTakeHook func()

// waitLandings waits, for at most laneStopWait, for the landings in flight to
// finish and reply: a server that is told to stop answers the batches it took,
// where one that dies does not (and its outposts send them again).
func (s *Server) waitLandings() {
	done := make(chan struct{})
	go func() { s.landWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(laneStopWait):
		slog.Warn("ingest landings still running after the stop", "facility", "ingest")
	}
}

// attemptOf reads the attempt header: 1 when it is absent or not a positive
// number.
func attemptOf(h nats.Header) uint64 {
	var n uint64
	if _, err := fmt.Sscan(h.Get(collection.AttemptHeader), &n); err != nil || n < 1 {
		return 1
	}
	return n
}

// ackMsg is a telemetry request as the jetstream.Msg handleTelemetry lands:
// its ack is the commit's reply, its Term (a batch refused for good, its
// refusal recorded) the same reply since the outpost has nothing more to do
// with it, and its Nak the retry reply. It answers once, whichever way
// handleTelemetry answers first.
type ackMsg struct {
	subject string
	data    []byte
	header  nats.Header
	attempt uint64
	respond func(word string) error

	once sync.Once
	word string
	err  error
}

func newAckMsg(subject string, data []byte, header nats.Header, attempt uint64, respond func(string) error) *ackMsg {
	return &ackMsg{subject: subject, data: data, header: header, attempt: attempt, respond: respond}
}

// answer sends word, the first time; later answers are ignored.
func (m *ackMsg) answer(word string) error {
	m.once.Do(func() {
		m.word = word
		m.err = m.respond(word)
	})
	return m.err
}

// finish answers retry if handleTelemetry returned without answering, so an
// outpost is never left to time out on a batch the server has let go of.
func (m *ackMsg) finish() { _ = m.answer(collection.AckRetry) }

// unavailable answers busy: the landing failed because the database is away,
// not because of the batch, so the outpost sends it again without counting it.
func (m *ackMsg) unavailable() error { return m.answer(collection.AckBusy) }

// maxAttempts is the bound nakOrTerm abandons a failing batch at.
func (m *ackMsg) maxAttempts() uint64 { return maxRequestAttempts }

func (m *ackMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{NumDelivered: m.attempt}, nil
}
func (m *ackMsg) Data() []byte         { return m.data }
func (m *ackMsg) Headers() nats.Header { return m.header }
func (m *ackMsg) Subject() string      { return m.subject }
func (m *ackMsg) Reply() string        { return "" }

// Ack and DoubleAck are called by handleTelemetry only after the landing's
// commit, which is what makes the reply the commit's word.
func (m *ackMsg) Ack() error                      { return m.answer(collection.AckOK) }
func (m *ackMsg) DoubleAck(context.Context) error { return m.answer(collection.AckOK) }
func (m *ackMsg) Nak() error                      { return m.answer(collection.AckRetry) }
func (m *ackMsg) NakWithDelay(time.Duration) error {
	return m.answer(collection.AckRetry)
}
func (m *ackMsg) InProgress() error { return nil }
func (m *ackMsg) Term() error       { return m.answer(collection.AckOK) }
func (m *ackMsg) TermWithReason(string) error {
	return m.answer(collection.AckOK)
}

// landDeadline bounds one landing, from its first query to its commit, well
// above a normal commit: a database cut off at the network never errors, and
// without a bound the landing holds its slot until the OS gives up the
// connection (minutes). A landing past it is cancelled, answered, and its
// slot freed.
var landDeadline = 2 * time.Minute
