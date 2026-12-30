//go:build linux

package outpost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The outpost's udp endpoints (#1037) against a real component socket on
// loopback: each endpoint's own bound socket, the request rung over it, polls
// and commands borrowing it, the arm conversation, the gate, and the foreign
// datagram flush. The simulated panel end to end is run_udp_test.go.

// component is a udp peer answering a line protocol, one datagram a line.
type component struct {
	conn     *net.UDPConn
	requests atomic.Int32
	mu       sync.Mutex
	got      []string
	answer   func(string) []string
	drop     func(n int32) bool
	lastFrom *net.UDPAddr
}

func newComponent(t *testing.T, answer func(string) []string) *component {
	t.Helper()
	return newComponentAt(t, net.IPv4(127, 0, 0, 1), answer)
}

// newComponentAt is a component on its own loopback address: the address,
// not the port, is what tells the component from a stranger (#1103).
func newComponentAt(t *testing.T, ip net.IP, answer func(string) []string) *component {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	p := &component{conn: c, answer: answer}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			line := strings.TrimRight(string(buf[:n]), "\r\n")
			k := p.requests.Add(1)
			p.mu.Lock()
			p.got = append(p.got, line)
			p.lastFrom = from
			drop, answer := p.drop, p.answer
			p.mu.Unlock()
			if drop != nil && drop(k) {
				continue
			}
			for _, out := range answer(line) {
				_, _ = c.WriteToUDP([]byte(out+"\r\n"), from)
			}
		}
	}()
	return p
}

func (p *component) addr() string { return p.conn.LocalAddr().String() }

func (p *component) set(answer func(string) []string, drop func(int32) bool) {
	p.mu.Lock()
	p.answer, p.drop = answer, drop
	p.mu.Unlock()
}

func (p *component) lines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.got...)
}

func (p *component) count(line string) int {
	n := 0
	for _, l := range p.lines() {
		if l == line {
			n++
		}
	}
	return n
}

func nvpAnswers(line string) []string {
	switch {
	case line == "GET INPUT":
		return []string{"INPUT hdmi1"}
	case line == "SUBSCRIBE INPUT":
		return []string{"OK"}
	case strings.HasPrefix(line, "SET INPUT "):
		return []string{"INPUT " + strings.TrimPrefix(line, "SET INPUT ")}
	}
	return []string{"-ERR unknown"}
}

const udpLadder = `{"ping":true,"transport":"request","request":{"line":"GET INPUT","reply":{"prefix":"INPUT ","error":{"prefix":"-ERR"}}},"session":false}`

func udpProbeTask(id, endpointID, params string) collection.TaskSpec {
	var l driver.EffectiveLadder
	_ = json.Unmarshal([]byte(udpLadder), &l)
	return collection.TaskSpec{ID: id, Mode: "probe", Transport: "udp", EndpointID: endpointID, EndpointName: "udp",
		EndpointParams: json.RawMessage(params), Ladder: &l, Fingerprint: "fp-1"}
}

func udpListenTask(id, endpointID, params string) collection.TaskSpec {
	return collection.TaskSpec{ID: id, Mode: "listen", Transport: "udp", EndpointID: endpointID, EndpointName: "udp",
		EndpointParams: json.RawMessage(params), Fingerprint: "fp-1",
		Spec: json.RawMessage(`{"driver":"newtron-nvp-udp","function":"events","arm":["SUBSCRIBE INPUT"],
			"match":{"prefix":"EVT "},
			"emits":[{"name":"video-input","lane":"property","extract":{"regex":"^EVT INPUT (\\S+)$"}}]}`)}
}

func udpPollTask(id, endpointID, params string) collection.TaskSpec {
	return collection.TaskSpec{ID: id, Mode: "poll", Transport: "udp", EndpointID: endpointID, EndpointName: "udp",
		EndpointParams: json.RawMessage(params), Fingerprint: "fp-1",
		Spec: json.RawMessage(`{"driver":"newtron-nvp-udp","function":"status",
			"request":{"line":"GET INPUT","reply":{"prefix":"INPUT "}},
			"emits":[{"name":"video-input","lane":"property","extract":{"regex":"^INPUT (\\S+)$"}}]}`)}
}

func udpParams(target string, extra ...string) string {
	return `{"target":"` + target + `","timeout":"600ms"` + strings.Join(extra, "") + `}`
}

func TestDesiredDatagrams(t *testing.T) {
	t.Parallel()
	a := udpParams("10.0.0.5:51327", `,"listen-port":"51400"`)
	badPort := udpParams("10.0.0.6:51327", `,"listen-port":"a lot"`)
	tasks := []collection.TaskSpec{
		udpPollTask("p1", "ep-1", a),
		udpListenTask("l2", "ep-1", a),
		udpListenTask("l1", "ep-1", a),
		listenTask("t1", "ep-2", "10.0.0.7:51325"), // tcp: a held session, never a socket
		udpPollTask("b1", "ep-3", badPort),
		udpPollTask("n1", "ep-4", `{}`),
		udpPollTask("x1", "", a), // an older server: no endpoint id
	}
	want, refused := desiredDatagrams(tasks)
	if len(want) != 1 {
		t.Fatalf("desired = %+v, want one socket (ep-1)", want)
	}
	got := want["ep-1"]
	if got.conn.target != "10.0.0.5:51327" || got.conn.listenPort != 51400 || got.taskID != "l1" {
		t.Fatalf("ep-1 socket = %+v, want its target, its listen port, and its lowest task", got)
	}
	if len(got.listeners) != 2 || strings.Join(got.arm, ",") != "SUBSCRIBE INPUT,SUBSCRIBE INPUT" {
		t.Fatalf("ep-1 listeners %d arm %v, want both listen tasks and their arm lines", len(got.listeners), got.arm)
	}
	if got.timeout != 600*time.Millisecond {
		t.Fatalf("ep-1 timeout = %s", got.timeout)
	}
	if !strings.Contains(refused["ep-3"], "listen-port") || refused["ep-4"] == "" || len(refused) != 2 {
		t.Fatalf("refused = %v, want the bad listen port and the empty target named", refused)
	}
	// A listen port given as a number reads the same.
	num, _ := desiredDatagrams([]collection.TaskSpec{udpPollTask("p", "ep", udpParams("10.0.0.5:1", `,"listen-port":51401`))})
	if num["ep"].conn.listenPort != 51401 {
		t.Fatalf("a numeric listen port = %+v", num["ep"])
	}
}

func newDatagramManager(t *testing.T, c *capture) *sessionManager {
	t.Helper()
	m := newSessionManager(map[string]collection.SessionDialer{}, c.hooks(&transitionLog{}))
	t.Cleanup(m.closeAll)
	return m
}

func samplesByName(dps []collection.Sample) map[string]collection.Sample {
	out := map[string]collection.Sample{}
	for _, d := range dps {
		out[d.Name] = d
	}
	return out
}

func TestTheUDPRequestRungIsTheTransportRung(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	m := newDatagramManager(t, c)
	task := udpProbeTask("r1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{task})
	runner := &collection.Runner{}

	dps, err := collectProbe(t.Context(), runner, task, m)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	got := samplesByName(dps)
	if r := got[collection.SignalEndpointResponsive]; r.Text != "up" || r.Labels[collection.ReasonLabel] != string(collection.Responded) {
		t.Fatalf("responsive = %+v, want up, responded", r)
	}
	if rtt, ok := got[collection.SignalUDPResponseTime]; !ok || rtt.Value <= 0 {
		t.Fatalf("udp-response-time = %+v, want the answer's time", rtt)
	}
	if _, ok := got[collection.SignalTCPOpen]; ok {
		t.Fatalf("a udp endpoint landed tcp-open: %v", names(dps))
	}
	if up, ok := collection.EndpointReachability(dps); !ok || !up {
		t.Fatalf("verdict = %v, %v; the request rung decides a udp endpoint's verdict", up, ok)
	}

	// The component falls silent: not responsive, timed out, no timing.
	peer.set(nvpAnswers, func(int32) bool { return true })
	dps, err = collectProbe(t.Context(), runner, task, m)
	if err != nil {
		t.Fatal(err)
	}
	got = samplesByName(dps)
	if r := got[collection.SignalEndpointResponsive]; r.Text != "down" || r.Labels[collection.ReasonLabel] != string(collection.Timedout) {
		t.Fatalf("silent responsive = %+v, want down, timeout", r)
	}
	if r := got[collection.SignalEndpointResponsiveReason]; r.Text != string(collection.Timedout) {
		t.Fatalf("silent responsive reason = %+v, want the text timeout", r)
	}
	if _, ok := got[collection.SignalUDPResponseTime]; ok {
		t.Fatal("a lost request landed a timing")
	}
	if up, ok := collection.EndpointReachability(dps); !ok || up {
		t.Fatalf("silent verdict = %v, %v, want down", up, ok)
	}
}

// A udp endpoint whose address the guard refuses has no socket, and its
// request rung reads it down with the guard's sentence, never an error every
// tick that leaves it awaiting a probe (#3513).
func TestTheUDPRequestRungReadsAGuardRefusedTargetDownWithTheGuardsSentence(t *testing.T) {
	t.Parallel()
	m := newDatagramManager(t, newCapture())
	m.guard = &collection.Guard{}
	task := udpProbeTask("r1", "ep-1", udpParams("127.0.0.1:51327"))
	m.reconcile([]collection.TaskSpec{task})
	dps, err := collectProbe(t.Context(), &collection.Runner{}, task, m)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	const sentence = "the server does not connect to loopback addresses (127.0.0.1)"
	got := samplesByName(dps)
	if r := got[collection.SignalEndpointResponsive]; r.Text != "down" || r.Labels[collection.ReasonLabel] != sentence {
		t.Fatalf("guarded responsive = %+v, want down with the guard's sentence", r)
	}
	if up, ok := collection.EndpointReachability(dps); !ok || up {
		t.Fatalf("guarded verdict = %v, %v, want down", up, ok)
	}
}

func TestTheUDPRequestRungReadsAClosedPortRefused(t *testing.T) {
	t.Parallel()
	// A privileged port: no test process can bind it, so it stays closed.
	closed := "127.0.0.1:1"
	m := newDatagramManager(t, newCapture())
	task := udpProbeTask("r1", "ep-1", udpParams(closed))
	m.reconcile([]collection.TaskSpec{task})
	dps, err := collectProbe(t.Context(), &collection.Runner{}, task, m)
	if err != nil {
		t.Fatal(err)
	}
	if r := samplesByName(dps)[collection.SignalEndpointResponsive]; r.Text != "down" || r.Labels[collection.ReasonLabel] != string(collection.Refused) {
		t.Fatalf("closed port responsive = %+v, want down, refused", r)
	}
	// The reason is stored beside the verdict (#2567), so the console reads a
	// closed port apart from silence.
	if r := samplesByName(dps)[collection.SignalEndpointResponsiveReason]; r.Text != string(collection.Refused) || !r.IsText {
		t.Fatalf("closed port responsive reason = %+v, want the text refused", r)
	}
}

// A terminal reply gates the endpoint at the transport rung (nothing logs in
// over udp), and beneath the gate no request is sent under that fingerprint.
func TestAUDPTerminalReplyGatesTheEndpoint(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, func(string) []string { return []string{"-ERR locked"} })
	m := newDatagramManager(t, newCapture())
	task := udpProbeTask("r1", "ep-1", udpParams(peer.addr()))
	task.Session = &driver.SessionSpec{Terminal: []driver.TerminalRule{{Class: driver.ClassAuth, Match: driver.Match{Prefix: "-ERR locked"}}}}
	m.reconcile([]collection.TaskSpec{task})
	runner := &collection.Runner{}
	first, err := collectProbe(t.Context(), runner, task, m)
	if err != nil {
		t.Fatal(err)
	}
	if r := samplesByName(first)[collection.SignalEndpointResponsive]; r.Text != "up" || r.Labels[collection.ReasonLabel] != "responded" {
		t.Fatalf("terminal reply responsive = %+v, want up, responded: the reply proved the component there (#2294)", r)
	}
	gt, ok := m.refusedAt("ep-1", rungResponsive)
	if !ok || gt.class != driver.ClassAuth || gt.rung != rungResponsive {
		t.Fatalf("gate = %+v, %v; want the transport rung gated, class auth", gt, ok)
	}
	sent := peer.requests.Load()
	_, err = collectProbe(t.Context(), runner, task, m)
	var held *heldError
	if !errors.As(err, &held) {
		t.Fatalf("a rung beneath the gate = %v, want it held", err)
	}
	if peer.requests.Load() != sent {
		t.Fatal("a request went out beneath the gate")
	}
	if r := samplesByName(heldSamples(held.gate))[collection.SignalEndpointResponsive]; r.Text != "up" || !strings.HasPrefix(r.Labels[collection.ReasonLabel], "held: auth since ") {
		t.Fatalf("gated responsive = %+v, want up, held: auth since <ts> (#2294)", r)
	}
	// A poll and a command beneath the gate fail fast, sending nothing.
	poll := udpPollTask("p1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{task, poll})
	if _, out, _ := executeDelivery(t.Context(), runner, collection.CommandDelivery{ID: 1, Transport: "udp", EndpointID: "ep-1", Line: "SET INPUT hdmi2"}, m); !strings.Contains(out, "gated") {
		t.Fatalf("a gated command = %q, want it refused as gated", out)
	}
	if peer.requests.Load() != sent {
		t.Fatal("a command went out beneath the gate")
	}
}

func TestAUDPPollRidesTheEndpointsSocketAndRetries(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	peer.set(nvpAnswers, func(n int32) bool { return n <= 2 })
	m := newDatagramManager(t, newCapture())
	poll := udpPollTask("p1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{poll})
	dps, faults := collectDriverTask(t.Context(), &collection.Runner{}, poll, m)
	if len(faults) != 0 {
		t.Fatalf("faults: %v", faults)
	}
	if v := samplesByName(dps)["video-input"]; v.Text != "hdmi1" {
		t.Fatalf("poll samples = %+v, want video-input through the retries", dps)
	}
	if peer.count("GET INPUT") != 3 {
		t.Fatalf("the component saw %v; a poll re-sends a lost request twice by default", peer.lines())
	}
	// No socket for the endpoint: the poll faults by name.
	if _, faults := collectDriverTask(t.Context(), &collection.Runner{}, udpPollTask("p2", "ep-9", udpParams(peer.addr())), m); len(faults) != 1 || !strings.Contains(faults[0].Error(), "udp") {
		t.Fatalf("faults = %v, want the missing socket named", faults)
	}
}

func TestAUDPCommandIsSentOnceUnlessItDeclaresRetries(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	m := newDatagramManager(t, newCapture())
	m.reconcile([]collection.TaskSpec{udpPollTask("p1", "ep-1", udpParams(peer.addr()))})
	runner := &collection.Runner{}
	d := collection.CommandDelivery{ID: 1, Transport: "udp", EndpointID: "ep-1", Line: "SET INPUT hdmi2", Reply: &driver.Reply{Prefix: "INPUT "}}
	reply, out, _ := executeDelivery(t.Context(), runner, d, m)
	if out != "" || reply != "INPUT hdmi2" {
		t.Fatalf("command = %q, %q; want the component's answer", reply, out)
	}
	peer.set(nvpAnswers, func(int32) bool { return true })
	d.ID, d.Line = 2, "SET INPUT hdmi3"
	if _, out, _ := executeDelivery(t.Context(), runner, d, m); out == "" {
		t.Fatal("a lost command reported success")
	}
	time.Sleep(50 * time.Millisecond)
	if n := peer.count("SET INPUT hdmi3"); n != 1 {
		t.Fatalf("the component saw SET INPUT hdmi3 %d times; with no retries a command is sent once", n)
	}
	base := peer.requests.Load()
	peer.set(nvpAnswers, func(n int32) bool { return n == base+1 }) // the first send is lost
	d.ID, d.Line, d.Retries = 3, "SET INPUT dp1", 2
	if reply, out, _ := executeDelivery(t.Context(), runner, d, m); out != "" || reply != "INPUT dp1" {
		t.Fatalf("a command declaring retries = %q, %q; want it answered on a retry", reply, out)
	}
	// A refusal carries the component's text.
	peer.set(func(string) []string { return []string{"-ERR no such input"} }, nil)
	d.ID, d.Line, d.Retries = 4, "SET INPUT vga", 0
	d.Reply = &driver.Reply{Prefix: "INPUT ", Error: &driver.Match{Prefix: "-ERR"}}
	if reply, out, _ := executeDelivery(t.Context(), runner, d, m); reply != "-ERR no such input" || !strings.Contains(out, "-ERR no such input") {
		t.Fatalf("a refused command = %q, %q", reply, out)
	}
}

func TestAUDPEndpointArmsAtOpenAndOnRecovery(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	m := newDatagramManager(t, c)
	p := udpParams(peer.addr())
	probe, listen := udpProbeTask("r1", "ep-1", p), udpListenTask("l1", "ep-1", p)
	m.reconcile([]collection.TaskSpec{probe, listen})
	eventually(t, "the arm at open", func() bool { return peer.count("SUBSCRIBE INPUT") == 1 })
	runner := &collection.Runner{}
	if _, err := collectProbe(t.Context(), runner, probe, m); err != nil {
		t.Fatal(err)
	}
	if peer.count("SUBSCRIBE INPUT") != 1 {
		t.Fatal("an endpoint already up re-armed")
	}
	// The component goes away and comes back (a reboot forgot its
	// subscriber): the rung's recovery re-arms.
	peer.set(nvpAnswers, func(int32) bool { return true })
	if _, err := collectProbe(t.Context(), runner, probe, m); err != nil {
		t.Fatal(err)
	}
	peer.set(nvpAnswers, nil)
	if _, err := collectProbe(t.Context(), runner, probe, m); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the re-arm on recovery", func() bool { return peer.count("SUBSCRIBE INPUT") >= 2 })

	// The component's push lands under the listen task.
	peer.mu.Lock()
	to := peer.lastFrom
	peer.mu.Unlock()
	if _, err := peer.conn.WriteToUDP([]byte("EVT INPUT dp1\r\n"), to); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the push", func() bool {
		for _, s := range c.samplesOf("l1") {
			if s.Name == "video-input" && s.Text == "dp1" {
				return true
			}
		}
		return false
	})
}

// A udp endpoint's pushes count into the collection report as a held
// session's do (#1369), and a socket closed before the window is taken keeps
// its counts.
func TestAUDPEndpointReportsItsListenersPushes(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	m := newDatagramManager(t, c)
	task := udpListenTask("l1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{task})
	held := m.datagrams["ep-1"]
	if held == nil {
		t.Fatal("no socket held for the endpoint")
	}
	held.router.Claim(driver.LineMessage("EVT INPUT dp1"))
	held.router.Unclaimed(driver.LineMessage("NOISE"))
	m.closeDatagram("ep-1", held, "rebinding")
	report := newCollectionReport(time.Minute, 0, t0)
	m.reportPushes(report)
	got := reportValues(t, report.take(t0.Add(time.Minute), publishTasks([]collection.TaskSpec{task})))["l1"]
	if got[probekeys.PushMessageCount] != 1 || got[probekeys.PushUnclaimedCount] != 1 {
		t.Fatalf("window = %v, want 1 claimed and 1 unclaimed after the socket closed", got)
	}
}

func TestAUDPEndpointDropsAndLogsAnotherSourcesDatagramsOncePerTick(t *testing.T) {
	// Serial: it swaps the slog default to count the drop log lines.
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	m := newDatagramManager(t, c)
	m.reconcile([]collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr()))})
	held := m.datagrams["ep-1"]
	if held == nil {
		t.Fatal("no socket held for the endpoint")
	}
	stranger := newComponentAt(t, net.IPv4(127, 0, 0, 2), nil)
	for i := 0; i < 2; i++ {
		if _, err := stranger.conn.WriteTo([]byte("EVT INPUT dp1\r\n"), held.sock.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "both counted", func() bool { return held.sock.ForeignCount() == 2 })
	var buf bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	m.flushUnclaimed()
	m.flushUnclaimed()
	slog.SetDefault(prior)
	if n := strings.Count(buf.String(), "foreign datagrams dropped"); n != 1 || !strings.Contains(buf.String(), "count=2") || !strings.Contains(buf.String(), stranger.addr()) {
		t.Fatalf("log = %q, want one line counting both, naming the source", buf.String())
	}
	if got := c.samplesOf("l1"); len(got) != 0 {
		t.Fatalf("a stranger's datagram published %+v", got)
	}
}

func TestAUDPSocketRebindsOnlyWhenWhatItDependsOnChanges(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	other := newComponent(t, nvpAnswers)
	m := newDatagramManager(t, newCapture())
	// A port picked and released can be taken before the bind, by a
	// concurrent run: pick again until the endpoint binds it.
	var port int
	var p string
	for try := 0; ; try++ {
		free, err := net.ListenUDP("udp4", &net.UDPAddr{})
		if err != nil {
			t.Fatal(err)
		}
		port = free.LocalAddr().(*net.UDPAddr).Port
		_ = free.Close()
		p = udpParams(peer.addr(), fmt.Sprintf(`,"listen-port":"%d"`, port))
		m.reconcile([]collection.TaskSpec{udpListenTask("l1", "ep-1", p)})
		if m.datagrams["ep-1"] != nil {
			break
		}
		if try == 5 {
			t.Fatalf("no free port bound in %d tries: %v", try+1, m.datagramRefused)
		}
	}
	first := m.datagrams["ep-1"].sock
	if got := first.LocalAddr().(*net.UDPAddr).Port; got != port {
		t.Fatalf("bound %d, want the listen port %d", got, port)
	}
	// A listener re-hash (a new task id) keeps the socket.
	m.reconcile([]collection.TaskSpec{udpListenTask("l9", "ep-1", p)})
	if m.datagrams["ep-1"].sock != first {
		t.Fatal("a re-hash rebound the socket")
	}
	// A new target rebinds.
	m.reconcile([]collection.TaskSpec{udpListenTask("l9", "ep-1", udpParams(other.addr(), fmt.Sprintf(`,"listen-port":"%d"`, port)))})
	if m.datagrams["ep-1"].sock == first {
		t.Fatal("a new target kept the old socket")
	}
	// The endpoint leaves the worklist: its socket closes.
	m.reconcile(nil)
	if len(m.datagrams) != 0 {
		t.Fatalf("held %v after the endpoint left", m.datagrams)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(patience(3 * time.Second))
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Beneath a gate nothing is sent under its fingerprint, the arm included: a
// outpost restarted onto a carried-back gate opens the socket and arms nothing,
// and once the gate lifts (an operator's :retry moves the fingerprint) the
// first answered rung arms (review of #1037, finding 1).
func TestAUDPEndpointArmsNothingBeneathAGate(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	m := newDatagramManager(t, newCapture())
	p := udpParams(peer.addr())
	gated := func(fp, rej string) []collection.TaskSpec {
		probe, listen := udpProbeTask("r1", "ep-1", p), udpListenTask("l1", "ep-1", p)
		probe.Fingerprint, listen.Fingerprint = fp, fp
		probe.Rejection, listen.Rejection = rej, rej
		return []collection.TaskSpec{probe, listen}
	}
	held := rejection.Gate{Rung: string(rungResponsive), Class: driver.ClassAuth, Fingerprint: "fp-1"}.String()
	m.reconcile(gated("fp-1", held))
	if _, ok := m.refusedAt("ep-1", rungResponsive); !ok {
		t.Fatal("the carried-back gate was not adopted")
	}
	time.Sleep(300 * time.Millisecond)
	if got := peer.lines(); len(got) != 0 {
		t.Fatalf("the component got %v beneath the gate", got)
	}
	tasks := gated("fp-2", held)
	m.reconcile(tasks)
	if _, err := collectProbe(t.Context(), &collection.Runner{}, tasks[0], m); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the arm once the gate lifted", func() bool { return peer.count("SUBSCRIBE INPUT") == 1 })
}

// An arm line is an instantiation command, sent once: a component that
// subscribes silently gets one subscribe, never one per retry (finding 4).
func TestAUDPArmIsSentOnce(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	peer.set(nvpAnswers, func(int32) bool { return true })
	c := newCapture()
	m := newDatagramManager(t, c)
	m.reconcile([]collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr()))})
	eventually(t, "the arm reported", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.arms) == 1
	})
	time.Sleep(100 * time.Millisecond)
	if n := peer.count("SUBSCRIBE INPUT"); n != 1 {
		t.Fatalf("the component got SUBSCRIBE INPUT %d times, want once", n)
	}
}

// A reply to the request's error shape is the component answering: the
// rung reads responsive and lands that answer's round trip, so an endpoint
// answering -ERR still has a timing series (ported from #1105).
func TestTheUDPRequestRungTimesAnErrorShapedAnswer(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, func(string) []string { return []string{"-ERR busy"} })
	m := newDatagramManager(t, newCapture())
	task := udpProbeTask("r1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{task})
	dps, err := collectProbe(t.Context(), &collection.Runner{}, task, m)
	if err != nil {
		t.Fatal(err)
	}
	got := samplesByName(dps)
	if r := got[collection.SignalEndpointResponsive]; r.Text != "up" {
		t.Fatalf("responsive = %+v, want up: an error-shaped reply is an answer", r)
	}
	if rtt, ok := got[collection.SignalUDPResponseTime]; !ok || rtt.Value <= 0 {
		t.Fatalf("udp-response-time = %+v, want the answer's time", rtt)
	}
}

// A panic in an endpoint's arm goroutine (#1636) is recovered, never the
// outpost's end, and the arm runs again on the next reconcile: the component
// may never have heard the subscribe the panic cut short.
func TestAUDPArmPanicIsRecoveredAndReArmsOnTheNextReconcile(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	hooks := c.hooks(&transitionLog{})
	record := hooks.arm
	var once sync.Once
	hooks.arm = func(taskID, endpoint, line, reply string, err error) {
		once.Do(func() { panic("arm hook blew up") })
		record(taskID, endpoint, line, reply, err)
	}
	m := newSessionManager(map[string]collection.SessionDialer{}, hooks)
	t.Cleanup(m.closeAll)
	tasks := []collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr()))}
	m.reconcile(tasks)
	eventually(t, "the arm the panic cut short", func() bool { return peer.count("SUBSCRIBE INPUT") == 1 })
	h := m.datagrams["ep-1"]
	eventually(t, "the arm goroutine's end", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return !h.arming
	})
	m.reconcile(tasks)
	eventually(t, "the re-arm", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.arms) == 1
	})
	if n := peer.count("SUBSCRIBE INPUT"); n != 2 {
		t.Fatalf("the component got SUBSCRIBE INPUT %d times, want the cut-short arm and the re-arm", n)
	}
	m.reconcile(tasks)
	time.Sleep(100 * time.Millisecond)
	if n := peer.count("SUBSCRIBE INPUT"); n != 2 {
		t.Fatalf("a clean arm re-armed again: %d subscribes", n)
	}
}

// A socket whose reader died (a panic on its routing) is rebound and
// re-armed on the next reconcile, not held dead until the worklist moves.
func TestAUDPSocketWhoseReaderDiedIsReboundOnTheNextReconcile(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	c := newCapture()
	m := newDatagramManager(t, c)
	tasks := []collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr()))}
	m.reconcile(tasks)
	eventually(t, "the arm at open", func() bool { return peer.count("SUBSCRIBE INPUT") == 1 })
	dead := m.datagrams["ep-1"].sock
	_ = dead.Close()
	m.reconcile(tasks)
	if m.datagrams["ep-1"] == nil || m.datagrams["ep-1"].sock == dead {
		t.Fatal("the dead socket was kept")
	}
	eventually(t, "the re-arm on the new socket", func() bool { return peer.count("SUBSCRIBE INPUT") == 2 })
}

// A udp endpoint whose target is a name follows the name when it moves
// (#1104): the request rung re-resolves each tick and the socket's peer moves
// in place, so the next request goes to the new address and the socket stays
// bound.
func TestTheUDPRequestRungFollowsAMovedName(t *testing.T) {
	// Serial: it swaps the slog default to count the move log lines.
	x := newComponent(t, nvpAnswers)
	y := newComponentAt(t, net.IPv4(127, 0, 0, 2), nvpAnswers)
	var mu sync.Mutex
	current := x.conn.LocalAddr().(*net.UDPAddr)
	var failure error
	m := newDatagramManager(t, newCapture())
	m.datagramResolve = func(_ context.Context, network, target string) (*net.UDPAddr, error) {
		mu.Lock()
		defer mu.Unlock()
		return current, failure
	}
	task := udpProbeTask("r1", "ep-1", udpParams("component.test:5000"))
	m.reconcile([]collection.TaskSpec{task})
	held := m.datagrams["ep-1"]
	if held == nil {
		t.Fatalf("no socket: %v", m.datagramRefused)
	}
	runner := &collection.Runner{}
	rung := func() collection.Sample {
		dps, err := collectProbe(t.Context(), runner, task, m)
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		return samplesByName(dps)[collection.SignalEndpointResponsive]
	}
	var buf bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prior)

	if r := rung(); r.Text != "up" || x.requests.Load() != 1 {
		t.Fatalf("first tick: %+v, x got %d requests", r, x.requests.Load())
	}
	mu.Lock()
	current = y.conn.LocalAddr().(*net.UDPAddr)
	mu.Unlock()
	if r := rung(); r.Text != "up" || y.requests.Load() != 1 || x.requests.Load() != 1 {
		t.Fatalf("after the move: %+v, x=%d y=%d requests, want the request at y", r, x.requests.Load(), y.requests.Load())
	}
	if r := rung(); r.Text != "up" {
		t.Fatalf("third tick: %+v", r)
	}
	if n := strings.Count(buf.String(), "udp target moved"); n != 1 || !strings.Contains(buf.String(), y.addr()) {
		t.Fatalf("log = %q, want one move line naming the new address", buf.String())
	}

	// A resolve failure keeps sending to the last address, without a rebind.
	mu.Lock()
	failure = &net.DNSError{Err: "no such host", Name: "component.test", IsNotFound: true}
	mu.Unlock()
	if r := rung(); r.Text != "up" || y.requests.Load() != 3 {
		t.Fatalf("resolve failure: %+v, y got %d requests, want the last address kept", r, y.requests.Load())
	}
	m.reconcile([]collection.TaskSpec{task})
	if m.datagrams["ep-1"] != held {
		t.Fatal("a moved name rebound the socket: the target string is the key, and it did not change")
	}
}

// A listen port is part of what the socket depends on: changing only it (the
// target and the terminal rules unchanged) closes the held socket for a new
// one (#1104). The endpoint starts with no listen port, so the outpost picks
// one; the change then names that same port, which differs from the key (unset)
// though the bound port does not, so only a rebind on the key can tell.
func TestAUDPSocketRebindsWhenOnlyTheListenPortChanges(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	m := newDatagramManager(t, newCapture())
	m.reconcile([]collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr()))})
	held := m.datagrams["ep-1"]
	if held == nil {
		t.Fatalf("no socket: %v", m.datagramRefused)
	}
	port := held.sock.LocalAddr().(*net.UDPAddr).Port
	m.reconcile([]collection.TaskSpec{udpListenTask("l1", "ep-1", udpParams(peer.addr(), fmt.Sprintf(`,"listen-port":"%d"`, port)))})
	// The port the old socket held is free the moment it closes, so a
	// concurrent run can take it before the new bind: that leaves no socket,
	// which is as much a rebind as a new one.
	if now := m.datagrams["ep-1"]; now == held || (now != nil && now.sock == held.sock) {
		t.Fatal("a changed listen port kept the old socket")
	}
	if held.sock.Err() == nil {
		t.Fatal("a changed listen port left the old socket open")
	}
}

// A resolver that never answers cannot stall the tick: the re-resolve is bound
// by half the endpoint's timeout, the last address is kept, and the request
// goes to it, so the whole tick still ends within the endpoint's timeout
// (#1104).
func TestTheUDPRequestRungBoundsAHungResolve(t *testing.T) {
	t.Parallel()
	x := newComponent(t, nvpAnswers)
	var hang atomic.Bool
	cancelled := make(chan struct{})
	m := newDatagramManager(t, newCapture())
	m.datagramResolve = func(ctx context.Context, network, target string) (*net.UDPAddr, error) {
		if !hang.Load() {
			return x.conn.LocalAddr().(*net.UDPAddr), nil
		}
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}
	task := udpProbeTask("r1", "ep-1", udpParams("component.test:5000")) // timeout 600ms
	m.reconcile([]collection.TaskSpec{task})
	if m.datagrams["ep-1"] == nil {
		t.Fatalf("no socket: %v", m.datagramRefused)
	}
	hang.Store(true)
	start := time.Now()
	dps, err := collectProbe(t.Context(), &collection.Runner{}, task, m)
	took := time.Since(start)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if r := samplesByName(dps)[collection.SignalEndpointResponsive]; r.Text != "up" || x.requests.Load() != 1 {
		t.Fatalf("hung resolve: %+v, x got %d requests, want the last address kept and asked", r, x.requests.Load())
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("the hung resolve was never cancelled")
	}
	if took > 600*time.Millisecond+200*time.Millisecond {
		t.Fatalf("the tick took %s, want it within the 600ms endpoint timeout", took)
	}
}

func TestAUDPSocketRebindsWhenTheTerminalRulesChange(t *testing.T) {
	t.Parallel()
	peer := newComponent(t, nvpAnswers)
	m := newDatagramManager(t, newCapture())
	task := udpProbeTask("r1", "ep-1", udpParams(peer.addr()))
	m.reconcile([]collection.TaskSpec{task})
	first := m.datagrams["ep-1"].sock
	task.Session = &driver.SessionSpec{Terminal: []driver.TerminalRule{{Class: driver.ClassAuth, Match: driver.Match{Prefix: "-ERR locked"}}}}
	m.reconcile([]collection.TaskSpec{task})
	if m.datagrams["ep-1"].sock == first {
		t.Fatal("changed terminal rules kept the old socket")
	}
}
