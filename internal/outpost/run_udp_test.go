//go:build linux

package outpost_test

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The line protocol as datagrams end to end (#1037): Postgres, the bus, a
// real outpost, and the simulated panel's NVP datagram face, on ephemeral
// ports, so two runs from one worktree never collide.

// closedUDPPort is a port nothing in a test binds: privileged, so no
// unprivileged process (a concurrent run's outpost or fixture) can hold it.
const closedUDPPort = 1

func (s *gateStack) attachUDP(comp, outpostName string, inputs map[string]string) *storage.Endpoint {
	s.t.Helper()
	drv := "newtron-nvp-udp"
	ep, err := s.gw.CreateEndpoint(s.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpostName, Choice: storage.AnyOutpost, Inputs: inputs, SecretRead: s.all, SecretBind: s.all}, s.all)
	if err != nil {
		s.t.Fatalf("attach %s: %v", drv, err)
	}
	return ep
}

// commandExecuted waits for the outpost's execution report of cmd to land. The
// command's status is not the wait: a push can settle it by observation while
// the exchange is still retrying, and the late reply then lands as an
// observation of its own. The report is written with that observation, after
// the exchange, retries included, has returned, so nothing of it is in flight.
func (s *gateStack) commandExecuted(cmd *storage.Command) {
	s.t.Helper()
	comp, err := s.gw.GetComponent(s.ctx, cmd.OwnerID, s.all)
	if err != nil {
		s.t.Fatalf("read component %s: %v", cmd.OwnerID, err)
	}
	deadline := time.Now().Add(patience(20 * time.Second))
	for time.Now().Before(deadline) {
		rec, err := s.gw.GetComponentCommand(s.ctx, comp.ID, cmd.ID, scope.Set{All: true})
		if err != nil {
			s.t.Fatalf("read command %d: %v", cmd.ID, err)
		}
		if rec.ExecutedAt != nil {
			s.t.Logf("command %d executed, %s by %s: %s", cmd.ID, rec.Status, rec.SettledBy, rec.Reason)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	s.t.Fatalf("command %d has no execution report after 20s", cmd.ID)
}

func (s *gateStack) owner() string {
	s.t.Helper()
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.gw.BootstrapOwner(s.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		s.t.Fatal(err)
	}
	owner, err := s.gw.AuthenticateBearer(s.ctx, hash)
	if err != nil || owner == nil {
		s.t.Fatalf("the owner: %v", err)
	}
	return owner.ID
}

// TestOutpostUDPEndpointExchangesAndListensInDatagrams: the shipped
// newtron-nvp-udp driver attached to the panel's datagram face, which drops
// 30% of datagrams each way. The request rung reads up through the loss
// and lands its timing, the status poll lands through its retries, and a
// command actuates; no tcp-open and no session-state land. A push from the
// panel lands with no poll, a datagram from another source to the
// endpoint's port is dropped, and a silent face and a closed port read not
// responsive.
func TestOutpostUDPEndpointExchangesAndListensInDatagrams(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newGateStack(t, "127.89.37.1", "edge-udp")
	s.panel.SetDatagramLoss(30)
	s.component("panel-1")
	port := s.port("udp")
	// No listen port: the outpost binds one of its own (a port picked and
	// released here could be taken by a concurrent run before the outpost binds
	// it), and the test reads it back from the panel, which learned it from
	// the subscribe.
	ep := s.attachUDP("panel-1", "edge-udp", map[string]string{"host": s.ip, "port": fmt.Sprint(port)})
	s.runOutpost("edge-udp")

	s.waitFor("panel-1", ep.Name, "endpoint-responsive", is("up"), "up, through the loss")
	s.waitFor("panel-1", ep.Name, "endpoint-reachable", is("up"), "up: the request rung is the verdict")
	s.waitFor("panel-1", ep.Name, "video-input", is("hdmi1"), "hdmi1, polled through the retries")
	if ms, ok := s.metric("panel-1", ep.Name, "udp-response-time"); !ok || ms <= 0 {
		t.Fatalf("udp-response-time = %v (%v), want a positive observation", ms, ok)
	}

	// A command actuates through the loss: the binding declares retries,
	// since SET INPUT names the input.
	owner := s.owner()
	cmd, err := s.gw.IssueCommand(s.ctx, owner, "component", "panel-1", "set-input", "", json.RawMessage(`"hdmi3"`), nil)
	if err != nil {
		t.Fatalf("issue set-input: %v", err)
	}
	s.waitFor("panel-1", ep.Name, "video-input", is("hdmi3"), "hdmi3, actuated over udp")
	if v := s.panel.ReadPath("status.video.input"); v != "hdmi3" {
		t.Fatalf("the panel shows %v, want hdmi3", v)
	}
	// hdmi3 can land from the panel's push while the exchange is still
	// retrying through the loss; a retried SET reaching the panel after the
	// next push, or the late reply landing as an observation, would put hdmi3
	// back over it. Wait for the exchange to be over before anything follows.
	s.commandExecuted(cmd)

	// Nothing connection-shaped lands for a datagram endpoint.
	if _, ok := s.metric("panel-1", ep.Name, "tcp-open"); ok {
		t.Fatal("a udp endpoint landed tcp-open")
	}
	if st := s.latest("panel-1", ep.Name, "session-state"); st != "" {
		t.Fatalf("a udp endpoint landed session-state %q", st)
	}

	// The push: another source selects dp1 on the panel, and the panel pushes
	// the change to the endpoint's port, its subscriber; it lands long before
	// the 30s poll would.
	s.panel.SetDatagramLoss(0)
	other, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	face := &net.UDPAddr{IP: net.ParseIP(s.ip), Port: port}
	if _, err := other.WriteToUDP([]byte("SET INPUT dp1\r\n"), face); err != nil {
		t.Fatal(err)
	}
	pushed := time.Now()
	s.waitFor("panel-1", ep.Name, "video-input", is("dp1"), "dp1, pushed")
	if took := time.Since(pushed); took > pushWindow {
		t.Fatalf("the change took %s, a poll's pace, not a push's", took)
	}

	// A stranger sends the endpoint's port a push of its own: dropped.
	var sources []string
	for _, src := range s.panel.DatagramSources() {
		if src != other.LocalAddr().String() {
			sources = append(sources, src)
		}
	}
	if len(sources) != 1 {
		t.Fatalf("the panel holds sources %v, want the endpoint's one socket", sources)
	}
	outpost, err := net.ResolveUDPAddr("udp4", sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.WriteToUDP([]byte("EVT INPUT usbc\r\n"), outpost); err != nil {
		t.Fatal(err)
	}
	// The proof is causal, not a window: the real peer pushes a third value
	// after the stranger's datagram, and the outpost reads its one socket in
	// order, so a claimed stranger would have landed before hdmi1 does. Wait on
	// that push, then read the ordered transitions since dp1: dp1, hdmi1, with
	// no usbc between.
	if _, err := other.WriteToUDP([]byte("SET INPUT hdmi1\r\n"), face); err != nil {
		t.Fatal(err)
	}
	s.waitFor("panel-1", ep.Name, "video-input", is("hdmi1"), "hdmi1, pushed after the stranger's datagram")
	trs, err := s.gw.PropertyTransitions(s.ctx, "panel-1", "video-input", observedAt("video-input", ep.Name), 0)
	if err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, tr := range trs {
		if tr.Value == "dp1" {
			seq = seq[:0]
		}
		if len(seq) > 0 || tr.Value == "dp1" {
			seq = append(seq, tr.Value)
		}
	}
	if got, want := strings.Join(seq, ","), "dp1,hdmi1"; got != want {
		t.Fatalf("video-input since dp1 = %s, want %s: a stranger's datagram was claimed", got, want)
	}

	// The face falls silent: not responsive, and the verdict is down.
	s.panel.SetDatagramLoss(100)
	s.waitFor("panel-1", ep.Name, "endpoint-responsive", is("down"), "down: the request goes unanswered")
	s.waitFor("panel-1", ep.Name, "endpoint-reachable", is("down"), "down")
	s.panel.SetDatagramLoss(0)
	s.waitFor("panel-1", ep.Name, "endpoint-responsive", is("up"), "up again")

	// A closed port: a privileged one, which no test process can bind, so
	// the host refuses the request, which the poll's fault names.
	s.component("panel-2")
	ep2 := s.attachUDP("panel-2", "edge-udp", map[string]string{"host": s.ip, "port": fmt.Sprint(closedUDPPort)})
	s.waitFor("panel-2", ep2.Name, "endpoint-responsive", is("down"), "down: the port is refused")
	s.waitFor("panel-2", ep2.Name, "endpoint-reachable", is("down"), "down")
	deadline := time.Now().Add(patience(10 * time.Second))
	for {
		evs, err := s.gw.ListComponentEvents(s.ctx, "panel-2", storage.HistoryRange{}, 20, storage.EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		refused := false
		for _, e := range evs {
			if e.Key == "collection-failed" && strings.Contains(e.Message, "connection refused") {
				refused = true
			}
		}
		if refused {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no collection-failed naming the refusal on panel-2: %+v", evs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
