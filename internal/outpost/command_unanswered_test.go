package outpost

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// TestADeliverySaysWhetherItsAnswerWasLost (#4253): the report tells the
// server a refused connection from a command that went out and drew nothing.
func TestADeliverySaysWhetherItsAnswerWasLost(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		// Take the line, then hang up with no answer.
		_, _ = c.Read(make([]byte, 64))
		_ = c.Close()
	}()
	runner := &collection.Runner{Line: collection.NewLineExchanger()}
	d := collection.CommandDelivery{ID: 1, CommandType: "set-input", Transport: "tcp", Target: l.Addr().String(), Line: "SET INPUT hdmi2"}
	if _, out, lost := executeDelivery(t.Context(), runner, d, nil); out == "" || !lost {
		t.Fatalf("hung up: outcome %q, unanswered %v, want a failure whose answer was lost", out, lost)
	}
	d.Target = nettest.RefusedAddr(t)
	if _, out, lost := executeDelivery(t.Context(), runner, d, nil); out == "" || lost {
		t.Fatalf("refused: outcome %q, unanswered %v, want a failure that never reached the component", out, lost)
	}
}

// refusing answers every line with its refusal.
func refusing(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Read(make([]byte, 64))
			_, _ = c.Write([]byte("-ERR busy\r\n"))
			_ = c.Close()
		}
	}()
	return l.Addr().String()
}

// TestATCPCommandWithNoHeldSessionReadsTheRefusal (#4253): the driver's
// error shape counts on a throwaway connection as it does on a session.
func TestATCPCommandWithNoHeldSessionReadsTheRefusal(t *testing.T) {
	t.Parallel()
	runner := &collection.Runner{Line: collection.NewLineExchanger()}
	d := collection.CommandDelivery{ID: 1, CommandType: "set-input", Transport: "tcp", Target: refusing(t), Line: "SET INPUT hdmi2",
		Reply: &driver.Reply{Prefix: "OK", Error: &driver.Match{Prefix: "-ERR"}}}
	reply, out, lost := executeDelivery(t.Context(), runner, d, nil)
	if reply != "-ERR busy" || !strings.Contains(out, "-ERR busy") || lost {
		t.Fatalf("reply %q, outcome %q, unanswered %v, want the component's refusal", reply, out, lost)
	}
}

// TestAFailureOnARedeliveryIsUnanswered (#4253): an outpost that restarted
// forgot what it ran, so failing the second time proves nothing about the
// first. One it remembers, or held back itself, is what it was.
func TestAFailureOnARedeliveryIsUnanswered(t *testing.T) {
	t.Parallel()
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)

	var deliver collection.CommandDelivery
	reports := make(chan collection.CommandStatus, 1)
	if _, err := nc.Subscribe(collection.CommandSubject("edge-9"), func(m *nats.Msg) {
		b, _ := json.Marshal(collection.CommandPullReply{Commands: []collection.CommandDelivery{deliver}})
		_ = m.Respond(b)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nc.Subscribe(collection.CommandStatusSubject("edge-9"), func(m *nats.Msg) {
		var st collection.CommandStatus
		_ = json.Unmarshal(m.Data, &st)
		reports <- st
		_ = m.Respond([]byte(collection.AckOK))
	}); err != nil {
		t.Fatal(err)
	}
	runner := &collection.Runner{Line: collection.NewLineExchanger()}
	target := nettest.RefusedAddr(t)
	var watched int
	watch := func(collection.SettleWatch) { watched++ }
	run := func(st *commandState, id int64, again bool) bool {
		deliver = collection.CommandDelivery{ID: id, CommandType: "set-input", Transport: "tcp", Target: target, Line: "ON", Redelivery: again,
			Watch: []collection.SettleWatch{{}}}
		runCommands(t.Context(), nc, "edge-9", "test", runner, nil, nil, st, nil, watch)
		select {
		case r := <-reports:
			if r.Error == "" || r.Unanswered == nil {
				t.Fatalf("report = %+v, want a failure that says whether it was answered", r)
			}
			return *r.Unanswered
		case <-time.After(5 * time.Second):
			t.Fatal("no report")
			return false
		}
	}
	state := newCommandState()
	if run(state, 1, false) {
		t.Error("first delivery: unanswered, want a failed run")
	}
	if run(state, 1, true) {
		t.Error("a remembered outcome sent again: unanswered, want what it was")
	}
	if watched != 0 {
		t.Errorf("a command that did not run was watched %d times", watched)
	}
	if !run(newCommandState(), 2, true) {
		t.Error("a redelivery this process never saw: failed, want unanswered")
	}
	// It may have run, so its reading is watched fast.
	if watched != 1 {
		t.Errorf("an unanswered command was watched %d times, want once", watched)
	}
	state.held[3] = time.Now()
	if run(state, 3, true) {
		t.Error("a command this process held back and then ran: unanswered, want a failed run")
	}
	// One held back that never ran is forgotten once it cannot be sent again.
	state.held[4] = time.Now().Add(-commandMemoryTTL - time.Minute)
	state.held[5] = time.Now()
	run(state, 6, false)
	if _, kept := state.held[4]; kept {
		t.Error("a held id past the delivery window is still remembered")
	}
	if _, kept := state.held[5]; !kept {
		t.Error("a held id inside the delivery window was forgotten")
	}
}

// TestARefusedUDPResendIsUnanswered (#4253): the first send may have run with
// its reply lost, so a refusal of the second says nothing about it.
func TestARefusedUDPResendIsUnanswered(t *testing.T) {
	t.Parallel()
	for name, lostFirst := range map[string]bool{"a resend": true, "the first send": false} {
		// A socket each: a line sent again leaves an answer owed on it.
		peer := newComponent(t, func(string) []string { return []string{"-ERR busy"} })
		m := newDatagramManager(t, newCapture())
		m.reconcile([]collection.TaskSpec{udpPollTask("p1", "ep-1", udpParams(peer.addr()))})
		runner := &collection.Runner{}
		d := collection.CommandDelivery{ID: 1, Transport: "udp", EndpointID: "ep-1", Line: "SET INPUT dp1", Retries: 2,
			Reply: &driver.Reply{Prefix: "INPUT ", Error: &driver.Match{Prefix: "-ERR"}}}
		base := peer.requests.Load()
		peer.set(func(string) []string { return []string{"-ERR busy"} }, func(n int32) bool { return lostFirst && n == base+1 })
		reply, out, lost := executeDelivery(t.Context(), runner, d, m)
		if reply != "-ERR busy" || !strings.Contains(out, "-ERR busy") || lost != lostFirst {
			t.Errorf("%s refused: reply %q, outcome %q, unanswered %v", name, reply, out, lost)
		}
	}
}

// TestADoubtedRefusalOnAHeldSessionIsUnanswered (#4253): an earlier line got
// no answer, so this refusal may be its late one, and this command may have
// run.
func TestADoubtedRefusalOnAHeldSessionIsUnanswered(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			// It ignores GET, and acknowledges the session's own lines.
			switch line := sc.Text(); {
			case strings.HasPrefix(line, "SET"):
				_, _ = c.Write([]byte("-ERR busy\r\n"))
			case line != "GET":
				_, _ = c.Write([]byte("OK\r\n"))
			}
		}
	}()
	m := newSessionManager(map[string]collection.SessionDialer{"tcp": collection.NewLineSessionDialer()},
		sessionHooks{transition: func(string, string, collection.SessionTransition) {}})
	t.Cleanup(m.closeAll)
	m.reconcile([]collection.TaskSpec{listenTask("l1", "ep-1", l.Addr().String())})
	for deadline := time.Now().Add(5 * time.Second); m.lookup("ep-1") == nil || !m.isUp("ep-1"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the session never came up")
		}
	}
	d := collection.CommandDelivery{ID: 1, CommandType: "set-input", Transport: "tcp", EndpointID: "ep-1", Line: "SET INPUT hdmi2",
		Reply: &driver.Reply{Prefix: "OK", Error: &driver.Match{Prefix: "-ERR"}}}
	runner := &collection.Runner{}
	send := func(name string, wantLost bool) {
		t.Helper()
		reply, out, lost := executeDelivery(t.Context(), runner, d, m)
		if reply != "-ERR busy" || !strings.Contains(out, "-ERR busy") || lost != wantLost {
			t.Errorf("%s: reply %q, outcome %q, unanswered %v", name, reply, out, lost)
		}
	}
	send("nothing owed", false)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	ignored := d
	ignored.Line = "GET"
	executeDelivery(ctx, runner, ignored, m)
	send("an answer owed", true)
}
