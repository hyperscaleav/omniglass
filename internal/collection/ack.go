package collection

import (
	"errors"
	"strings"
	"time"
)

// The ack an outpost waits for (#3300, #3303). A telemetry batch and a command
// status are each sent as a core NATS request, and the server replies only
// after the Postgres commit: the reply body is one of the words below. The
// outpost keeps what it sent until the word is AckOK, and sends it again under
// the same id on anything else but AckRefused, so a server that dies before
// its commit, or before its reply, loses nothing: the retry lands on a
// survivor, and the receipt (a batch id) or the command's own stamp keeps it
// from landing twice.
const (
	// AckOK is the commit: the batch landed, or had already landed under its
	// id, or was refused for good and its refusal recorded. The outpost drops
	// the batch.
	AckOK = "ok"
	// AckBusy is a server that cannot take the batch now and holds nothing
	// against it: its landing pool is full, the database is away (a
	// connection failure, a shutdown or recovery, a read-only
	// failover), or the server is stopping. The outpost backs off and sends
	// again, and the answer never counts toward the bound that abandons a
	// batch, so an outage of any length loses nothing the spool holds.
	AckBusy = "busy"
	// AckRetry is a landing that failed while the database answered (a
	// constraint or data error, a catalog read that fails on the data, a landing
	// that ran out its own deadline): the
	// outpost backs off and sends again, and counts it toward the bound that
	// abandons a batch no landing can take.
	AckRetry = "retry"
	// AckPaused is a server that will take nothing from this outpost until the
	// two run compatible versions (#3403, Compatible). The outpost holds the
	// batch and sends it again later, and the answer never counts toward the
	// bound that abandons a batch: an update of either side lands it.
	AckPaused = "paused"
	// AckRefused is a request the server will never take (no batch id, a
	// reply inbox that is not the outpost's own): the outpost drops it.
	AckRefused = "refused"
)

// AttemptHeader is the request header carrying how many times the outpost has
// sent this batch, counting the one in hand from 1. The server reads it to
// stop a batch whose landing keeps failing for good: past the bound it records
// the batch abandoned and acks it, so one poison batch never blocks every
// batch behind it (one is in flight per outpost).
const AttemptHeader = "Og-Attempt"

// The ways a reply is not the commit.
var (
	ErrAckBusy    = errors.New("the server's landing pool is full")
	ErrAckRetry   = errors.New("the server could not land the request, retry")
	ErrAckRefused = errors.New("the server refused the request")
	ErrAckPaused  = errors.New("the server runs a version this outpost does not work with, so it holds its data")
)

// IsAckWord reports whether a reply body is one of the ack words: what a
// server of this protocol answers a request with. A body that is not (a
// JetStream PubAck, another protocol's reply) is no answer from a server, and
// an outpost ignores it. Pure.
func IsAckWord(body []byte) bool {
	switch strings.TrimSpace(string(body)) {
	case AckOK, AckBusy, AckRetry, AckRefused, AckPaused:
		return true
	}
	return false
}

// AckResult reads a reply body: nil for AckOK, and for any other word the
// error that says what the outpost does next (ErrAckRefused is never
// retried). A body it does not know reads as a retry; an outpost does not get
// that far with one, since it ignores any reply that is not an ack word
// (IsAckWord).
func AckResult(body []byte) error {
	switch strings.TrimSpace(string(body)) {
	case AckOK:
		return nil
	case AckBusy:
		return ErrAckBusy
	case AckRefused:
		return ErrAckRefused
	case AckPaused:
		return ErrAckPaused
	default:
		return ErrAckRetry
	}
}

// ackBackoffBase and ackBackoffCap bound the wait before a request is sent
// again.
const (
	ackBackoffBase = 250 * time.Millisecond
	ackBackoffCap  = 15 * time.Second
)

// AckBackoff is the wait before the attempt-th send of a request that was not
// acked (attempt 1 is the first retry): the base doubled each attempt up to
// the cap, then jittered by rnd (in [0, 1)) over its upper half, so outposts
// that failed together, or a restarted server meeting every outpost's backlog,
// do not retry together. Pure.
func AckBackoff(attempt int, rnd float64) time.Duration {
	d := ackBackoffCap
	if attempt >= 1 && attempt <= 32 {
		d = min(ackBackoffBase<<(attempt-1), ackBackoffCap)
	}
	return d/2 + time.Duration(rnd*float64(d/2))
}
