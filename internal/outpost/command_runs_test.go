package outpost

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// TestAReadingListsTheCommandsRunBeforeIt (#4335): a command is listed once
// its run is over, or, for a value a component pushed, once it is being sent;
// never once it failed, or its settle window closed.
func TestAReadingListsTheCommandsRunBeforeIt(t *testing.T) {
	t.Parallel()
	now := time.Now()
	r := newCommandRuns()
	r.now = func() time.Time { return now }
	want := func(when string, read, push []int64) {
		t.Helper()
		if got := r.beforeRead(); !slices.Equal(got, read) {
			t.Errorf("%s: a poll lists %v, want %v", when, got, read)
		}
		if got := r.beforePush(); !slices.Equal(got, push) {
			t.Errorf("%s: a push lists %v, want %v", when, got, push)
		}
	}
	want("nothing run", nil, nil)
	r.sending(7, 30_000)
	want("being sent", nil, []int64{7})
	r.ran(7, 30_000)
	want("run", []int64{7}, []int64{7})
	r.sending(3, 10_000)
	r.refused(3)
	want("the next one refused", []int64{7}, []int64{7})
	r.relist([]collection.CommandRun{{ID: 2, SettleMs: 5_000}})
	want("one handed back after a restart", []int64{2, 7}, []int64{2, 7})
	r.ran(9, 0)
	want("one with no window left", []int64{2, 7}, []int64{2, 7})
	now = now.Add(5 * time.Second)
	want("the shorter window closed", []int64{7}, []int64{7})
	now = now.Add(25 * time.Second)
	want("both closed", nil, nil)

	var none *commandRuns
	none.ran(1, 1000)
	if got := none.beforeRead(); got != nil {
		t.Errorf("an outpost that keeps no list lists %v", got)
	}
}

// commandServer is a server that hands out deliver and ran on every pull, and
// keeps each pull and each report it was sent.
type commandServer struct {
	nc      *nats.Conn
	reply   collection.CommandPullReply
	pulls   chan string
	reports chan collection.CommandStatus
}

func newCommandServer(t *testing.T, outpost string) *commandServer {
	t.Helper()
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
	s := &commandServer{nc: nc, pulls: make(chan string, 4), reports: make(chan collection.CommandStatus, 4)}
	if _, err := nc.Subscribe(collection.CommandSubject(outpost), func(m *nats.Msg) {
		s.pulls <- string(m.Data)
		b, _ := json.Marshal(s.reply)
		_ = m.Respond(b)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nc.Subscribe(collection.CommandStatusSubject(outpost), func(m *nats.Msg) {
		var st collection.CommandStatus
		_ = json.Unmarshal(m.Data, &st)
		s.reports <- st
		_ = m.Respond([]byte(collection.AckOK))
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestARestartedOutpostListsWhatItRanBefore (#4335): the first pull asks for
// the commands the outpost ran before it started, and its readings list them.
// Later pulls do not ask.
func TestARestartedOutpostListsWhatItRanBefore(t *testing.T) {
	t.Parallel()
	s := newCommandServer(t, "edge-10")
	s.reply.Ran = []collection.CommandRun{{ID: 41, SettleMs: 60_000}}
	m := &sessionManager{runs: newCommandRuns()}
	st := newCommandState()
	for i, want := range []bool{true, false} {
		if _, ok := pullCommands(t.Context(), s.nc, "edge-10", "test", m, st, nil); !ok {
			t.Fatal("the pull failed")
		}
		var asked collection.CommandPull
		if data := <-s.pulls; data != "" {
			if err := json.Unmarshal([]byte(data), &asked); err != nil {
				t.Fatal(err)
			}
		}
		if asked.Started != want {
			t.Errorf("pull %d asks for earlier runs: %v, want %v", i+1, asked.Started, want)
		}
	}
	if got := m.runs.beforeRead(); !slices.Equal(got, []int64{41}) {
		t.Errorf("its readings list %v, want 41", got)
	}
}

// TestARestartedOutpostAsksUntilItsRunsAreRead (#4335): a server that could
// not read what the outpost ran is asked again on the next pull.
func TestARestartedOutpostAsksUntilItsRunsAreRead(t *testing.T) {
	t.Parallel()
	s := newCommandServer(t, "edge-12")
	m := &sessionManager{runs: newCommandRuns()}
	st := newCommandState()
	for i, reply := range []collection.CommandPullReply{
		{RanUnread: true},
		{Ran: []collection.CommandRun{{ID: 41, SettleMs: 60_000}}},
	} {
		s.reply = reply
		if _, ok := pullCommands(t.Context(), s.nc, "edge-12", "test", m, st, nil); !ok {
			t.Fatal("the pull failed")
		}
		if data := <-s.pulls; data != `{"started":true}` {
			t.Errorf("pull %d sends %q, want it to ask for earlier runs", i+1, data)
		}
	}
	if got := m.runs.beforeRead(); !slices.Equal(got, []int64{41}) {
		t.Errorf("its readings list %v, want 41", got)
	}
}

// TestAnOutpostSaysItListsOnlyWhatItLists (#4335): a server from before the
// settle time was sent gives no time to list a command for, so the outpost
// does not claim to list it, and the server judges it as an older outpost's.
// A command the outpost remembers running is listed when it is sent again.
func TestAnOutpostSaysItListsOnlyWhatItLists(t *testing.T) {
	t.Parallel()
	s := newCommandServer(t, "edge-11")
	m := &sessionManager{runs: newCommandRuns()}
	st := newCommandState()
	runner := &collection.Runner{Line: collection.NewLineExchanger()}
	refused := nettest.RefusedAddr(t)
	run := func(id, settleMs int64, again bool) collection.CommandStatus {
		t.Helper()
		s.reply.Commands = []collection.CommandDelivery{{ID: id, CommandType: "set-input", Transport: "tcp", Target: refused, Line: "ON", SettleMs: settleMs, Redelivery: again}}
		runCommands(t.Context(), s.nc, "edge-11", "test", runner, m, nil, st, nil, nil)
		<-s.pulls
		select {
		case r := <-s.reports:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("no report")
			return collection.CommandStatus{}
		}
	}
	if r := run(1, 0, false); r.ListsRuns {
		t.Error("a command with no settle time: the outpost claims to list it")
	}
	if r := run(2, 60_000, false); !r.ListsRuns {
		t.Error("a command with a settle time: the outpost does not say it lists runs")
	}
	if got := m.runs.beforeRead(); len(got) != 0 {
		t.Errorf("two refused commands: its readings list %v, want none", got)
	}
	if r := run(3, 60_000, true); !r.ListsRuns || !*r.Unanswered {
		t.Errorf("a redelivery that may have run before: report %+v, want unanswered and listed", r)
	}
	st.executed[4] = commandOutcome{at: time.Now()}
	if r := run(4, 60_000, true); !r.ListsRuns || r.Error != "" {
		t.Errorf("a remembered run: report %+v, want it as it was, and listed", r)
	}
	if got := m.runs.beforeRead(); !slices.Equal(got, []int64{3, 4}) {
		t.Errorf("its readings list %v, want 3 and 4", got)
	}
}
