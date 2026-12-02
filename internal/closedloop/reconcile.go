// Package closedloop is the closed loop (#1639): what each simulated
// endpoint saw arrive, reconciled hop by hop against what its outpost sent and
// what landed. It is pure arithmetic over reads someone else takes: the lab
// harness (internal/labfootprint) brackets a measured window, and the server
// (Ring) brackets a sliding one, and both read the same gaps.
package closedloop

import (
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// This file is the closed loop (#1639): what each simulated endpoint saw
// arrive, reconciled hop by hop against what its outpost sent and what landed.
// Each outpost is read twice, at the window's start and end, and each read is a
// bracket of three (the simulator, the outpost, the simulator again), so a
// request in transit between two reads is a masking term printed beside its
// gap, never a gap. Every gap is a lower bound: positive only where something
// was lost. The arithmetic is pure; the reads are the caller's.

// The hops of the loop, in the order a request travels them.
const (
	// GapConnectNotAccepted: a connection the outpost opened that the sim
	// never accepted.
	GapConnectNotAccepted = "connect-not-accepted"
	// GapSentNotReceived: a request whose bytes left the outpost and never
	// reached the sim.
	GapSentNotReceived = "sent-not-received"
	// GapReceivedNotSettled: a request the sim received and never settled.
	GapReceivedNotSettled = "received-not-settled"
	// GapAnsweredNotReturned: an answer the sim gave that the outpost never got.
	GapAnsweredNotReturned = "answered-not-returned"
	// GapPublishedNotLanded: a batch the bus acknowledged with no receipt.
	GapPublishedNotLanded = "published-not-landed"
	// GapSpoolDropped: a batch the outpost's spool gave up on.
	GapSpoolDropped = "spool-dropped"
	// GapUnhitEndpoint: an enabled poll target the sim saw nothing for.
	GapUnhitEndpoint = "unhit-endpoint"
	// GapRestarted is the one entry an outpost whose counters reset gets.
	GapRestarted = "restarted"
)

// GapNames is every hop's gap, in travel order.
func GapNames() []string {
	return []string{GapConnectNotAccepted, GapSentNotReceived, GapReceivedNotSettled,
		GapAnsweredNotReturned, GapPublishedNotLanded, GapSpoolDropped, GapUnhitEndpoint}
}

// How a gap reads.
const (
	// ReadingLoss: the count was lost.
	ReadingLoss = "loss"
	// ReadingImpaired: the outpost's sim carried an applied impairment, which
	// loses traffic on purpose below the sim's view.
	ReadingImpaired = "impaired"
	// ReadingRestarted: a counter reset between the reads, or the sim's
	// served fleet did not hold still over them, so no figure for the outpost is
	// meaningful.
	ReadingRestarted = "restarted"
	// ReadingNotObserved: the kernel answers it (icmp), so the sim never sees it.
	ReadingNotObserved = "not observed by the sim"
)

// The masking terms: what can hide a loss inside each gap's lower bound.
const (
	maskedByBacklog         = "connections still in the kernel backlog at the end read"
	maskedByOutpostInFlight = "requests in flight at the outpost's end read"
	maskedByReturn          = "answers in flight, answers late past the outpost's timeout, and untallied traffic on the protocol"
	maskedByReceiptEdges    = "receipts landed in the margin before the window, in the lane's backlog at its start, or after its end"
	maskedByUnhitSample     = "unhit devices past the sample, not checked against the targets"
)

// ReceiptCount is one outpost's telemetry receipts around the window [T0, T1].
// Landed counts every receipt landed after T0 minus the acknowledgement wait
// (the generous superset); Margin how many of those landed before T0,
// Backlog how many from T0 until the ingest lane drained past the start read
// (batches the bus acknowledged before the window can land there), and
// AfterEnd how many after T1. Margin, Backlog and AfterEnd are the masking
// term.
type ReceiptCount struct {
	Landed   int64 `json:"landed"`
	Margin   int64 `json:"margin"`
	Backlog  int64 `json:"backlog"`
	AfterEnd int64 `json:"after_end"`
}

// PollTarget is one enabled poll task's endpoint, at the interval it actually
// runs (OutpostCadence.Interval).
type PollTarget struct {
	ComponentID string
	Transport   string
	Interval    time.Duration
}

// OutpostBracket is one outpost's two bracketed reads and what the database and
// the task table say about its window.
type OutpostBracket struct {
	Outpost    string
	Start, End collection.EndpointObservation
	Receipts   ReceiptCount
	Targets    []PollTarget
	Window     time.Duration
	// Between is the sim reads taken between the window's ends (the ring's
	// brackets inside it), read for an impairment applied and lifted, or a
	// change to the sim's served fleet, inside the window. The lab harness
	// takes none.
	Between []collection.SimObservation
}

// ClosedLoopGap is one gap on one outpost. Count is the lower bound read as
// Reading; Masked is the term printed beside it (MaskedBy names it);
// AnsweredLate is the part of Masked the sim answered after the outpost gave up.
type ClosedLoopGap struct {
	Gap          string `json:"gap"`
	Outpost      string `json:"outpost"`
	Protocol     string `json:"protocol,omitempty"`
	Count        int64  `json:"count"`
	Masked       int64  `json:"masked,omitempty"`
	MaskedBy     string `json:"masked_by,omitempty"`
	AnsweredLate int64  `json:"answered_late,omitempty"`
	ComponentID  string `json:"component_id,omitempty"`
	Reading      string `json:"reading"`
}

// Reconcile reads one outpost's gaps. An outpost whose outpost or sim restarted, any of
// whose counters went backwards, or whose sim's served fleet changed, gets a
// single restarted entry. On an outpost
// whose sim carries an applied impairment, every gap reads impaired.
func Reconcile(b OutpostBracket) []ClosedLoopGap {
	if restarted(b) {
		return []ClosedLoopGap{{Gap: GapRestarted, Outpost: b.Outpost, Reading: ReadingRestarted}}
	}
	reading := ReadingLoss
	if impaired(b) {
		reading = ReadingImpaired
	}
	var out []ClosedLoopGap
	add := func(g ClosedLoopGap) {
		g.Count, g.Masked, g.AnsweredLate = max(g.Count, 0), max(g.Masked, 0), max(g.AnsweredLate, 0)
		if g.Count == 0 && g.Masked == 0 && g.AnsweredLate == 0 {
			return
		}
		g.Outpost = b.Outpost
		if g.Reading == "" {
			g.Reading = reading
		}
		out = append(out, g)
	}
	s1, s1a, s2b, s2 := b.Start.SimBefore, b.Start.SimAfter, b.End.SimBefore, b.End.SimAfter

	// Connections pool across every listener (#1647): the outpost knows the
	// transport it dialed, the sim the listener that accepted, and the two
	// need not agree (a tcp probe of a port the sim serves http on). The
	// widest sim span (first read to last) carries the most the sim could
	// have seen, so the difference is a floor.
	connects := outpostConnections(b) - simAccepted(s1, s2)
	connectsUnserved := min(max(connects, 0), unservedPolls(b, ""))
	add(ClosedLoopGap{Gap: GapConnectNotAccepted, MaskedBy: maskedByBacklog + unservedTerm(connectsUnserved),
		Count: connects - connectsUnserved, Masked: connectsUnserved})

	// The request hops, per transport the outpost tallied. A tally transport is
	// named as the sim's protocol, so the rows pair by name.
	for _, n2 := range b.End.Outpost.Transports {
		p := n2.Transport
		n1 := tallyRow(b.Start.Outpost, p)
		sent := n2.Sent - n1.Sent
		received := s2.Protocol(p).Received - s1.Protocol(p).Received
		lost := sent - received - n2.InFlight
		toUnserved := min(max(lost, 0), unservedPolls(b, p))
		add(ClosedLoopGap{Gap: GapSentNotReceived, Protocol: p, MaskedBy: maskedByOutpostInFlight + unservedTerm(toUnserved),
			Count: lost - toUnserved, Masked: n2.InFlight + toUnserved})
		// Answers: the narrowest sim span (the start's second read to the
		// end's first) holds only answers given after the outpost's start read
		// and before its end read. Each one came back, is in flight, timed
		// out at the outpost, or belongs to traffic the outpost does not tally.
		replied := func(o collection.SimProtocolObservation) int64 {
			return o.Answered + o.Refused + o.Challenged + o.Error
		}
		got := func(c collection.TallyCounters) int64 { return c.Answered + c.Refused + c.Error }
		untallied := max(received-sent, 0)
		residual := replied(s2b.Protocol(p)) - replied(s1a.Protocol(p)) - (got(n2) - got(n1)) - n2.InFlight - untallied
		late := min(max(residual, 0), n2.TimedOut-n1.TimedOut)
		add(ClosedLoopGap{Gap: GapAnsweredNotReturned, Protocol: p, MaskedBy: maskedByReturn,
			Count: residual - late, Masked: n2.InFlight + late + untallied, AnsweredLate: late})
	}

	// Inside the sim: a request received is settled or in flight, so what
	// is neither at the last read and was not already at the start is the
	// window's loss. The counters only grow, so a residual left from before
	// the window is that window's, never this one's.
	for _, p := range s2.Protocols {
		add(ClosedLoopGap{Gap: GapReceivedNotSettled, Protocol: p.Protocol,
			Count: unsettled(p) - startUnsettled(b, p.Protocol)})
	}

	// The telemetry hops.
	add(ClosedLoopGap{Gap: GapPublishedNotLanded, MaskedBy: maskedByReceiptEdges,
		Count:  (b.End.Outpost.BatchesAcknowledged - b.Start.Outpost.BatchesAcknowledged) - b.Receipts.Landed,
		Masked: b.Receipts.Margin + b.Receipts.Backlog + b.Receipts.AfterEnd})
	add(ClosedLoopGap{Gap: GapSpoolDropped, Count: b.End.Outpost.BatchesDropped - b.Start.Outpost.BatchesDropped})

	out = append(out, unhit(b, reading)...)
	return out
}

// unservedTerm names the masking a poll to an unserved target adds, when any.
func unservedTerm(n int64) string {
	if n <= 0 {
		return ""
	}
	return ", and polls to targets the sim does not serve (not bound yet, or stopped)"
}

// unservedPolls is the most polls the outpost could have sent in the window to
// poll targets the sim does not serve, of one sim protocol (every protocol when
// empty). The node's worklist and the sim's device list move on their own
// clocks, so a target the sim has not bound yet, or has stopped serving, is
// polled and never received with no fleet change in the window (#1962). The
// sim names its served devices; when it did not (a fleet past the cap, an older sim, none served) no
// target is known unserved.
func unservedPolls(b OutpostBracket, protocol string) int64 {
	end := b.End.SimAfter
	if end.ServedTruncated || len(end.ServedIDs) == 0 {
		return 0
	}
	servedSet := make(map[string]bool, len(end.ServedIDs))
	for _, id := range end.ServedIDs {
		servedSet[id] = true
	}
	var n int64
	for _, t := range b.Targets {
		p, ok := collection.SimProtocolOf(t.Transport)
		if !ok || (protocol != "" && p != protocol) || t.Interval <= 0 || servedSet[t.ComponentID] {
			continue
		}
		// One more than the window holds: a poll lands on each edge.
		n += int64(b.Window/t.Interval) + 1
	}
	return n
}

// unhit names each poll target the window should have drawn at least twice
// that the sim's last read names as having seen nothing. The sim names a
// capped sample, so devices past it are a masking term. An icmp target is
// never seen by the sim; a push transport is never polled. TODO(#1663): check
// every target against what the sim saw inside the window, not since start.
func unhit(b OutpostBracket, reading string) []ClosedLoopGap {
	var out []ClosedLoopGap
	var icmp int64
	sampled := map[string]bool{}
	var protocols []string
	for _, t := range b.Targets {
		p, ok := dueProtocol(t, b.Window)
		if !ok {
			if t.Transport == "icmp" && due(t, b.Window) {
				icmp++
			}
			continue
		}
		if !slices.Contains(protocols, p) {
			protocols = append(protocols, p)
		}
		if slices.Contains(b.End.SimAfter.Protocol(p).UnhitSample, t.ComponentID) && !sampled[p+" "+t.ComponentID] {
			sampled[p+" "+t.ComponentID] = true
			out = append(out, ClosedLoopGap{Gap: GapUnhitEndpoint, Outpost: b.Outpost, Protocol: p, Count: 1, ComponentID: t.ComponentID, Reading: reading})
		}
	}
	for _, p := range protocols {
		o := b.End.SimAfter.Protocol(p)
		if past := int64(o.Unhit - len(o.UnhitSample)); past > 0 {
			out = append(out, ClosedLoopGap{Gap: GapUnhitEndpoint, Outpost: b.Outpost, Protocol: p, Masked: past, MaskedBy: maskedByUnhitSample, Reading: reading})
		}
	}
	if icmp > 0 {
		out = append(out, ClosedLoopGap{Gap: GapUnhitEndpoint, Outpost: b.Outpost, Protocol: "icmp", Count: icmp, Reading: ReadingNotObserved})
	}
	return out
}

// due is whether the window should draw the target at least twice.
func due(t PollTarget, window time.Duration) bool {
	return t.Interval > 0 && t.Interval < window/2
}

// dueProtocol is the sim protocol a target due in the window lands on; false
// when it is not due or the sim does not serve its transport.
func dueProtocol(t PollTarget, window time.Duration) (string, bool) {
	if !due(t, window) {
		return "", false
	}
	return collection.SimProtocolOf(t.Transport)
}

// outpostConnections is every connection the outpost opened inside the window,
// whatever transport it tallied it under.
func outpostConnections(b OutpostBracket) int64 {
	var n int64
	for _, n2 := range b.End.Outpost.Transports {
		n += n2.Connections - tallyRow(b.Start.Outpost, n2.Transport).Connections
	}
	return n
}

// simAccepted is every connection the sim's listeners accepted between two
// reads, whatever protocol the listener serves.
func simAccepted(from, to collection.SimObservation) int64 {
	var n int64
	for _, p := range to.Protocols {
		n += p.Accepted - from.Protocol(p.Protocol).Accepted
	}
	return n
}

// unsettled is the requests a sim read holds neither settled nor in flight.
func unsettled(p collection.SimProtocolObservation) int64 {
	return p.Received - p.Settled() - p.InFlight
}

// startUnsettled is a protocol's unsettled residual at the window's start:
// the larger of the start's two sim reads, never below 0. A read can only
// understate it (the sim raises in flight before received and an outcome
// before leaving flight, and the reader takes received, in flight, then the
// outcomes), so the larger is the nearer.
func startUnsettled(b OutpostBracket, protocol string) int64 {
	return max(unsettled(b.Start.SimBefore.Protocol(protocol)), unsettled(b.Start.SimAfter.Protocol(protocol)), 0)
}

// tallyRow is a transport's row in an outpost read, zero when it has none.
func tallyRow(s collection.RequestTallySnapshot, transport string) collection.TallyCounters {
	for _, c := range s.Transports {
		if c.Transport == transport {
			return c
		}
	}
	return collection.TallyCounters{Transport: transport}
}

// impaired is whether any of the outpost's sim reads, those between the ends
// included, carried an applied impairment. TODO(#1662): attribute an impairment to the protocol it
// impairs, and count the changes, so an unimpaired protocol on an impaired
// outpost still reads loss.
func impaired(b OutpostBracket) bool {
	for _, o := range simReads(b) {
		if o.Impaired > 0 {
			return true
		}
	}
	return false
}

// simReads is every sim read a bracket holds: its four ends, then the reads
// between them.
func simReads(b OutpostBracket) []collection.SimObservation {
	return append([]collection.SimObservation{b.Start.SimBefore, b.Start.SimAfter, b.End.SimBefore, b.End.SimAfter}, b.Between...)
}

// restarted is whether the outpost or its sim started again between the reads,
// any counter the reads compare went backwards, or the fleet the sim serves
// did not hold still (#1895).
func restarted(b OutpostBracket) bool {
	if !fleetSteady(b) {
		return true
	}
	sims := []collection.SimObservation{b.Start.SimBefore, b.Start.SimAfter, b.End.SimBefore, b.End.SimAfter}
	for i := 1; i < len(sims); i++ {
		if !sims[i].Started.Equal(sims[0].Started) {
			return true
		}
		for _, p := range sims[i-1].Protocols {
			q := sims[i].Protocol(p.Protocol)
			if q.Accepted < p.Accepted || q.Received < p.Received || q.Settled() < p.Settled() || q.StreamsOpened < p.StreamsOpened {
				return true
			}
		}
	}
	n1, n2 := b.Start.Outpost, b.End.Outpost
	if !n1.Started.Equal(n2.Started) || n2.BatchesAcknowledged < n1.BatchesAcknowledged || n2.BatchesDropped < n1.BatchesDropped {
		return true
	}
	for _, c1 := range n1.Transports {
		c2 := tallyRow(n2, c1.Transport)
		if c2.Connections < c1.Connections || c2.Sent < c1.Sent || c2.Settled() < c1.Settled() {
			return true
		}
	}
	return false
}

// fleetSteady is whether every sim read, those between the ends included, saw
// one served fleet: synced at least once, no sync starting or stopping devices,
// and one generation throughout. A request the outpost sent to a device the sim
// had not bound yet, or had just stopped, is sent and never received, and is
// no loss of the path (#1895).
func fleetSteady(b OutpostBracket) bool {
	sims := simReads(b)
	for _, o := range sims {
		if o.FleetGeneration == 0 || o.FleetChanging || o.FleetGeneration != sims[0].FleetGeneration {
			return false
		}
	}
	return true
}
