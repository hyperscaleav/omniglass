package outpost

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// A refused endpoint whose component goes away (#4062, #4022, #4078), through
// the run loop's own probe branch: what the outpost publishes while nothing
// is sent, and that nothing is sent. held_test.go tables the rule itself.

// scriptPinger answers a ping as it is told to: true an echo, false silence,
// and with off set an outpost that cannot ping at all.
type scriptPinger struct {
	mu     sync.Mutex
	answer bool
	off    bool
	delay  time.Duration
}

func (p *scriptPinger) Ping(context.Context, string, int, time.Duration) (collection.PingResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	time.Sleep(p.delay)
	switch {
	case p.off:
		return collection.PingResult{}, context.DeadlineExceeded
	case p.answer:
		return collection.PingResult{Received: 1, AvgRTT: time.Millisecond, Reason: collection.Responded}, nil
	}
	return collection.PingResult{Reason: collection.Timedout}, nil
}

func (p *scriptPinger) set(answer bool) {
	p.mu.Lock()
	p.answer = answer
	p.mu.Unlock()
}

// lossRig is a run loop whose published readings the test reads back.
type lossRig struct {
	t    *testing.T
	loop *reasonLoop
	task collection.TaskSpec
	bus  *stubPublisher
}

func newLossRig(t *testing.T, runner *collection.Runner, task collection.TaskSpec) *lossRig {
	t.Helper()
	r := &lossRig{t: t, loop: newReasonLoop(t, runner), task: task, bus: &stubPublisher{}}
	r.loop.spool = newTelemetrySpool("og.v1.telemetry.edge", "edge", r.bus.publish)
	r.loop.spool.afterFunc = (&fakeTimers{}).afterFunc
	t.Cleanup(r.loop.sessions.closeAll)
	return r
}

// heldRead is one probe's published reading of a key.
type heldRead struct {
	value string
	at    time.Time
}

// check runs one probe and returns what it published, by key.
func (r *lossRig) check() map[string]heldRead {
	r.t.Helper()
	r.bus.mu.Lock()
	from := len(r.bus.shipped)
	r.bus.mu.Unlock()
	r.loop.tick(r.task)
	if err := r.loop.spool.drain(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
	got := map[string]heldRead{}
	r.bus.mu.Lock()
	defer r.bus.mu.Unlock()
	for _, a := range r.bus.shipped[from:] {
		var b ogv1.TelemetryBatch
		if err := proto.Unmarshal(a.data, &b); err != nil {
			r.t.Fatal(err)
		}
		for _, g := range b.GetGroups() {
			for _, p := range g.GetProperties() {
				got[p.GetName()] = heldRead{strings.Trim(p.GetValueJson(), `"`), p.GetTs().AsTime()}
			}
		}
	}
	return got
}

func (r *lossRig) want(when string, got map[string]heldRead, verdict string) heldRead {
	r.t.Helper()
	for _, key := range []string{collection.SignalEndpointReachable, collection.SignalEndpointResponsive} {
		if got[key].value != verdict {
			r.t.Fatalf("%s: %s = %q, want %q", when, key, got[key].value, verdict)
		}
	}
	return got[collection.SignalEndpointReachable]
}

// unplugAndReplug is the story of both transports: refused and there, gone,
// and back, with sent the requests the component was sent.
func (r *lossRig) unplugAndReplug(ping *scriptPinger, sent func() int) {
	r.t.Helper()
	ping.set(true)
	r.want("the refusal itself", r.check(), collection.VerdictUp)
	before := sent()
	there := r.check()
	last := r.want("refused and there", there, collection.VerdictUp)
	if why := there[collection.SignalEndpointResponsiveReason].value; !strings.HasPrefix(why, "held: auth since ") || strings.Contains(why, "ping") {
		r.t.Fatalf("the reason of a live refusal = %q, want held: auth since <ts> alone", why)
	}

	ping.set(false)
	if one := r.want("one missed ping", r.check(), collection.VerdictUp); !one.at.Equal(last.at) {
		r.t.Fatalf("a check that heard nothing moved the time from %s to %s", last.at, one.at)
	}
	gone := r.check()
	r.want("two missed pings", gone, collection.VerdictDown)
	why := gone[collection.SignalEndpointResponsiveReason].value
	if !strings.HasPrefix(why, "held: auth since ") || !strings.Contains(why, "ping stopped answering") {
		r.t.Fatalf("the reason = %q, want it to say the ping stopped while the refusal is held", why)
	}
	again := r.check()
	r.want("still gone", again, collection.VerdictDown)
	if w := again[collection.SignalEndpointResponsiveReason].value; w != why {
		r.t.Fatalf("the reason moved from %q to %q while nothing changed", why, w)
	}

	ping.set(true)
	back := r.check()
	r.want("back", back, collection.VerdictUp)
	if w := back[collection.SignalEndpointResponsiveReason].value; w != there[collection.SignalEndpointResponsiveReason].value {
		r.t.Fatalf("the reason once back = %q, want the held refusal's own %q", w, there[collection.SignalEndpointResponsiveReason].value)
	}
	if n := sent(); n != before {
		r.t.Fatalf("%d requests went out beneath the refusal, want none", n-before)
	}
}

func refusingGetter() *snmpFake {
	return &snmpFake{err: &collection.TerminalError{Class: driver.ClassAuth, Reason: "the agent answered authorizationError for the community"}}
}

func TestARefusedSNMPEndpointStopsReadingUpWhenUnplugged(t *testing.T) {
	t.Parallel()
	ping, getter := &scriptPinger{}, refusingGetter()
	r := newLossRig(t, &collection.Runner{SNMP: getter, Ping: ping}, snmpProbeTask("fp-1"))
	r.unplugAndReplug(ping, getter.count)
}

// Over a real socket: the component answers its final refusal, then its
// socket closes with it.
func TestARefusedUDPEndpointStopsReadingUpWhenUnplugged(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, func(string) []string { return []string{"-ERR locked"} })
	task := udpProbeTask("r1", "ep-1", udpParams(peer.addr()))
	task.Session = &driver.SessionSpec{Terminal: []driver.TerminalRule{{Class: driver.ClassAuth, Match: driver.Match{Prefix: "-ERR locked"}}}}
	ping := &scriptPinger{}
	r := newLossRig(t, &collection.Runner{Ping: ping}, task)
	r.unplugAndReplug(ping, func() int { return int(peer.requests.Load()) })
}

// A component that never answers ping, or an outpost that cannot ping, gives
// the refusal nothing new to say: up, as the refusal left it, with the time
// of the refusal.
func TestARefusedEndpointThatNeverPingsKeepsItsLastAnswer(t *testing.T) {
	t.Parallel()
	for name, ping := range map[string]collection.Pinger{
		"it blocks ping": &scriptPinger{}, "the outpost cannot ping": &scriptPinger{off: true}, "no pinger": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLossRig(t, &collection.Runner{SNMP: refusingGetter(), Ping: ping}, snmpProbeTask("fp-1"))
			r.want("the refusal itself", r.check(), collection.VerdictUp)
			first := r.want("held", r.check(), collection.VerdictUp)
			for range 3 {
				if got := r.want("still held", r.check(), collection.VerdictUp); !got.at.Equal(first.at) {
					t.Fatalf("a check that heard nothing moved the time from %s to %s", first.at, got.at)
				}
			}
		})
	}
}

// A changed credential ends the refusal: the request goes out again and its
// answer decides, whatever ping says.
func TestAChangedCredentialEndsTheHeldReading(t *testing.T) {
	t.Parallel()
	ping, getter := &scriptPinger{answer: true}, refusingGetter()
	r := newLossRig(t, &collection.Runner{SNMP: getter, Ping: ping}, snmpProbeTask("fp-1"))
	r.check()
	r.check()
	ping.set(false)
	r.check()
	r.want("gone", r.check(), collection.VerdictDown)
	getter.set(map[string]string{driver.SysUpTimeOID: "1"}, nil)
	r.task = snmpProbeTask("fp-2")
	if got := r.check(); got[collection.SignalEndpointReachable].value != collection.VerdictUp || got[collection.SignalEndpointAuthenticated].value != "yes" {
		t.Fatalf("after the change = %v, want the new answer", got)
	}
}

// An outpost restarted while a refusal holds knows neither the last answer nor
// its pings, so it publishes no reading of either until a ping comes back, and
// it always publishes something: an endpoint that delivers nothing looks
// uncollected.
func TestARestartedOutpostReadsAHeldRefusalFromItsNextPing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		task collection.TaskSpec
		gate string
	}{
		"snmp": {snmpProbeTask("fp-1"), "authenticated auth fp-1"},
		"udp":  {udpProbeTask("r1", "ep-1", udpParams("127.0.0.1:9")), "responsive auth fp-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ping := &scriptPinger{off: true}
			tc.task.Rejection = tc.gate
			r := newLossRig(t, &collection.Runner{SNMP: refusingGetter(), Ping: ping}, tc.task)
			silent := func(when string) {
				t.Helper()
				got := r.check()
				if v, ok := got[collection.SignalEndpointReachable]; ok {
					t.Fatalf("%s: published %q, want no reading", when, v.value)
				}
				if len(got) == 0 {
					t.Fatalf("%s: published nothing at all", when)
				}
			}
			silent("no ping can be sent")
			ping.off = false
			silent("one missed ping")
			silent("two missed pings, none answered")
			ping.set(true)
			r.want("ping is back", r.check(), collection.VerdictUp)
			ping.set(false)
			r.check()
			r.want("gone", r.check(), collection.VerdictDown)
		})
	}
}

// The check that drew the refusal pinged too: an answer that came back after
// the refusal counts, so a component unplugged before the next check is
// still noticed.
func TestAComponentUnpluggedRightAfterItsRefusalStopsReadingUp(t *testing.T) {
	t.Parallel()
	ping := &scriptPinger{answer: true, delay: 30 * time.Millisecond}
	r := newLossRig(t, &collection.Runner{SNMP: refusingGetter(), Ping: ping}, snmpProbeTask("fp-1"))
	r.want("the refusal itself", r.check(), collection.VerdictUp)
	ping.set(false)
	r.want("one missed ping", r.check(), collection.VerdictUp)
	r.want("two missed pings", r.check(), collection.VerdictDown)
}

// refusedMeanwhile is a get that goes unanswered while something else on the
// endpoint draws the refusal.
type refusedMeanwhile struct{ refuse func() }

func (g refusedMeanwhile) Get(context.Context, string, string, []string, time.Duration) (map[string]string, error) {
	g.refuse()
	return nil, context.DeadlineExceeded
}

// A check already under way when a refusal lands may time out after it. The
// refusal was an answer, so that silence is not a down: a later held reading,
// dated from the refusal, could never replace it.
func TestACheckOverlappingARefusalLandsNoDown(t *testing.T) {
	t.Parallel()
	task := snmpProbeTask("fp-1")
	var r *lossRig
	r = newLossRig(t, &collection.Runner{Ping: &scriptPinger{}, SNMP: refusedMeanwhile{func() {
		r.loop.sessions.gates.recordAt(task.EndpointID, "fp-1", &collection.TerminalError{Class: driver.ClassAuth, Reason: "refused"}, rungAuthenticated)
	}}}, task)
	r.want("the overlapped check", r.check(), collection.VerdictUp)
}
