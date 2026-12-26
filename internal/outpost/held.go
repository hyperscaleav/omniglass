package outpost

import (
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
)

// What a held rung reads (ADR-4062). An snmp get carries the refused
// community and a udp endpoint's request drew the refusal, so while a refusal
// holds either one nothing is sent, and no probe is left to notice the
// component leaving. The refusal was an answer, so the rung reads up (#2294)
// until the ping, which needs no credential, says otherwise: it answered
// while the refusal held, then missed twice in a row. A component that has
// not answered a ping since the refusal is never called down by one.

// missesToLose is how many missed pings in a row read a held rung down: one
// is a blip, two is the component, as for a probe's own downs (downsToClose).
const missesToLose = 2

// heldPing is one check's ping as the held rung hears it: ran is false when
// none was sent (the ladder asks for none, or the outpost cannot ping).
type heldPing struct {
	ran, answered bool
	at            time.Time
}

// heldState is what is known of an endpoint while a refusal holds its rung:
// the last answer it gave and when, and its pings since the refusal began.
type heldState struct {
	// known is false for a refusal adopted after a restart: the answer on
	// record is another boot's, and stands until a ping says something.
	known bool
	up    bool
	at    time.Time
	// answered is whether any ping has come back since the refusal began;
	// misses the ones missed in a row since, and firstMiss the first of them.
	answered  bool
	misses    int
	firstMiss time.Time
	lastPing  time.Time
}

// judgeHeld is the one rule, for every transport: a held rung's state after a
// check that sent nothing but, perhaps, a ping. A ping from before the refusal
// (since) or already heard (two endpoints of a host share one) says nothing
// new, and a check that learned nothing leaves the answer and its time alone.
func judgeHeld(since time.Time, s heldState, p heldPing) heldState {
	if !p.ran || !p.at.After(since) || !p.at.After(s.lastPing) {
		return s
	}
	s.lastPing = p.at
	if p.answered {
		s.known, s.up, s.at = true, true, p.at
		s.answered, s.misses, s.firstMiss = true, 0, time.Time{}
		return s
	}
	if !s.answered {
		return s
	}
	if s.misses == 0 {
		s.firstMiss = p.at
	}
	s.misses++
	if s.misses >= missesToLose {
		s.known, s.up, s.at = true, false, p.at
	}
	return s
}

// heldPingOf reads a check's ping off the samples it landed.
func heldPingOf(pings []collection.Sample) heldPing {
	for _, d := range pings {
		if d.Name == collection.SignalICMPReachable {
			answered, _ := collection.ProbeReached(d)
			return heldPing{ran: true, answered: answered, at: d.TS}
		}
	}
	return heldPing{}
}

// heldError is a rung's answer when a refusal holds it and it sent nothing:
// runProbe turns it into a reading once the check's ping is in.
type heldError struct{ gate gate }

func (e *heldError) Error() string { return heldWhy(e.gate) }

// heldWhy is the reason a held rung reads as it does: the class that holds it
// and since when, and, once it is lost, that the ping stopped answering. It
// changes only when the reading does, so it lands once.
func heldWhy(gt gate) string {
	why := rejection.HeldReason + gt.class + " since " + gt.since.UTC().Format(time.RFC3339)
	if gt.probe.known && !gt.probe.up {
		why += ", and ping stopped answering at " + gt.probe.firstMiss.UTC().Format(time.RFC3339)
	}
	return why
}

// heldSamples is what a check of a held rung lands: the last answer and the
// verdict it decides, at the time that answer was given, so a check that
// learned nothing repeats it without making it look newer. A refused sign-in
// lands its no beside them, at the time of the refusal.
func heldSamples(gt gate) []collection.Sample {
	var dps []collection.Sample
	if gt.probe.known {
		verdict := collection.VerdictDown
		if gt.probe.up {
			verdict = collection.VerdictUp
		}
		dps = append(dps,
			collection.Sample{Name: collection.SignalEndpointResponsive, Text: verdict, IsText: true, TS: gt.probe.at,
				Labels: map[string]string{collection.ReasonLabel: heldWhy(gt)}},
			collection.Sample{Name: collection.SignalEndpointReachable, Text: verdict, IsText: true, TS: gt.probe.at})
		dps = withResponsiveReason(dps)
	}
	if gt.rung == rungAuthenticated {
		dps = append(dps, collection.Sample{Name: collection.SignalEndpointAuthenticated, Text: "no", IsText: true, TS: gt.since,
			Labels: map[string]string{collection.ReasonLabel: rejection.HeldReason + gt.class}})
	}
	return dps
}

// hearPing takes a check's ping into the refusal the rung was held by, and
// returns that gate as it now reads. A refusal lifted or replaced since the
// rung was judged keeps nothing: the reading was the old one's.
func (g *gates) hearPing(endpointID string, was gate, p heldPing) (gate, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	gt, ok := g.held[endpointID]
	if !ok || gt.fingerprint != was.fingerprint || !gt.since.Equal(was.since) || gt.fingerprint != g.current[endpointID] {
		return gate{}, false
	}
	gt.probe = judgeHeld(gt.since, gt.probe, p)
	g.held[endpointID] = gt
	return gt, true
}

// heldRung is the rung whose refusal leaves a transport nothing to send: a
// udp request's own, and the sign-in for snmp, whose every get carries it.
func heldRung(transport string) (rung, bool) {
	switch transport {
	case "udp":
		return rungResponsive, true
	case "snmp":
		return rungAuthenticated, true
	}
	return "", false
}

// refusedMeanwhile settles a check that ran its rung and ends with a refusal
// holding it. The refusal is the check's own (its reading is up), and the
// check's ping counts if it came back after it. Or something else drew it
// while the check waited in silence: a refusal is an answer, so the check is
// a held one, and that silence never lands as a down.
func (m *sessionManager) refusedMeanwhile(task collection.TaskSpec, dps, pings []collection.Sample) error {
	at, ok := heldRung(task.Transport)
	if !ok {
		return nil
	}
	gt, ok := m.refusedAt(task.EndpointID, at)
	if !ok {
		return nil
	}
	if up, judged := collection.EndpointReachability(dps); judged && !up {
		return &heldError{gt}
	}
	m.hearPing(task.EndpointID, gt, heldPingOf(pings))
	return nil
}
