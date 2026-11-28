package simhub

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

func at(s int) time.Time { return time.Unix(1_800_000_000+int64(s), 0).UTC() }

func TestRegistryCountsHitsOnListedComponents(t *testing.T) {
	r := New()
	r.now = func() time.Time { return at(0) }
	r.Pulled("edge-a", collection.SimCapabilities{LowPorts: true}, []string{"c1", "c2"})

	acc, rej := r.Report("edge-a", collection.SimHitBatch{
		Serving: []string{"c1", "c2", "c9"},
		Hits: []collection.SimHit{
			{ComponentID: "c1", Protocol: "http", At: at(1)},
			{ComponentID: "c1", Protocol: "snmp", At: at(3)},
			{ComponentID: "c1", Protocol: "http", At: at(2)},
			{ComponentID: "c9", Protocol: "http", At: at(4)}, // not handed to this outpost
		},
	})
	if acc != 3 || rej != 1 {
		t.Fatalf("accepted %d rejected %d, want 3 and 1", acc, rej)
	}
	st, ok := r.Status("edge-a")
	if !ok {
		t.Fatal("no status for an outpost that pulled")
	}
	if !st.Capabilities.LowPorts || !st.LastSeen.Equal(at(0)) {
		t.Fatalf("status = %+v", st)
	}
	c1 := st.Components["c1"]
	if c1.Count != 3 || c1.ByProtocol["http"] != 2 || c1.ByProtocol["snmp"] != 1 {
		t.Fatalf("c1 = %+v", c1)
	}
	if !c1.LastAt.Equal(at(0)) || c1.LastProtocol != "http" {
		t.Fatalf("c1 last = %v %s, want the batch's last hit at the server's time", c1.LastAt, c1.LastProtocol)
	}
	if _, ok := st.Components["c9"]; ok {
		t.Fatal("a hit on an unlisted component was recorded")
	}
	if !st.Serving["c1"] || !st.Serving["c2"] || st.Serving["c9"] {
		t.Fatalf("serving = %v, want only the listed devices", st.Serving)
	}
}

// A simulated component's websocket face reports its hits by "websocket" (#1366),
// and the hub counts them as it does every other protocol's: it used to
// reject each one, so a websocket-driven component showed no hits at all.
func TestRegistryCountsAWebsocketHit(t *testing.T) {
	r := New()
	r.now = func() time.Time { return at(0) }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})

	acc, rej := r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{
		{ComponentID: "c1", Protocol: "websocket", Method: "GET", Path: "/ws", At: at(1)},
	}})
	if acc != 1 || rej != 0 {
		t.Fatalf("accepted %d rejected %d, want the websocket hit counted", acc, rej)
	}
	st, _ := r.Status("edge-a")
	c1 := st.Components["c1"]
	if c1.Count != 1 || c1.ByProtocol["websocket"] != 1 || c1.LastProtocol != "websocket" {
		t.Fatalf("c1 = %+v, want one websocket hit", c1)
	}
}

// A hit the hub drops for its protocol used to vanish: the websocket drop
// (#1366) read as a component with no hits. The hub now says so, once for each
// protocol it will not count, naming the outpost, and bounded so a credential
// reporting made-up protocols cannot grow its memory or its log.
func TestRegistryTellsOnceForEachProtocolItWillNotCount(t *testing.T) {
	var buf bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prior) })

	r := New()
	r.now = func() time.Time { return at(0) }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{
		{ComponentID: "c1", Protocol: "made-up-1"}, {ComponentID: "c1", Protocol: "made-up-1"},
		{ComponentID: "c1", Protocol: "made-up-2"}, {ComponentID: "c1", Protocol: "http"},
		{ComponentID: "c9", Protocol: "made-up-3"}, // not handed to this outpost: the ordinary rejection, said nothing of
	}})
	r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c1", Protocol: "made-up-1"}}})
	logs := buf.String()
	for _, p := range []string{"made-up-1", "made-up-2"} {
		if n := strings.Count(logs, "protocol="+p); n != 1 {
			t.Errorf("told %d times of %s, want once:\n%s", n, p, logs)
		}
	}
	if !strings.Contains(logs, "outpost=edge-a") {
		t.Errorf("the notice does not name the outpost:\n%s", logs)
	}
	if strings.Contains(logs, "made-up-3") || strings.Contains(logs, "protocol=http") {
		t.Errorf("told of a hit that was not dropped for its protocol:\n%s", logs)
	}

	buf.Reset()
	many := collection.SimHitBatch{}
	for i := 0; i < 5*maxToldProtocols; i++ {
		many.Hits = append(many.Hits, collection.SimHit{ComponentID: "c1", Protocol: fmt.Sprintf("flood-%d", i)})
	}
	r.Report("edge-a", many)
	if n := strings.Count(buf.String(), "protocol=flood-"); n > maxToldProtocols {
		t.Errorf("told of %d distinct protocols, want at most %d", n, maxToldProtocols)
	}
}

func TestRegistryRejectsReportsBeforeAPull(t *testing.T) {
	r := New()
	acc, rej := r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c1", Protocol: "http"}}})
	if acc != 0 || rej != 1 {
		t.Fatalf("accepted %d rejected %d before any pull", acc, rej)
	}
	if _, ok := r.Status("edge-a"); ok {
		t.Fatal("status exists for an outpost that never pulled")
	}
}

func TestRegistryForgetsComponentsDroppedFromTheList(t *testing.T) {
	r := New()
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1", "c2"})
	r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c2", Protocol: "http", At: at(1)}}})
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	st, _ := r.Status("edge-a")
	if _, ok := st.Components["c2"]; ok {
		t.Fatal("c2 kept after the outpost stopped listing it")
	}
	if acc, _ := r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c2", Protocol: "http"}}}); acc != 0 {
		t.Fatal("hit accepted for a dropped device")
	}
}

func TestRegistryStatusIsACopy(t *testing.T) {
	r := New()
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c1", Protocol: "http", At: at(1)}}})
	st, _ := r.Status("edge-a")
	st.Components["c1"].ByProtocol["http"] = 99
	again, _ := r.Status("edge-a")
	if again.Components["c1"].ByProtocol["http"] != 1 {
		t.Fatal("mutating a status reached the registry")
	}
}

// A simulator's report cannot grow the registry without bound or pin its
// view: only known protocols count, a batch is capped, and the server
// stamps when it heard a hit.
func TestRegistryBoundsWhatAReportCanDo(t *testing.T) {
	r := New()
	r.now = func() time.Time { return at(100) }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})

	acc, rej := r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{
		{ComponentID: "c1", Protocol: "http", At: at(100_000_000)}, // a client clock far ahead
		{ComponentID: "c1", Protocol: "made-up-protocol-1"},
		{ComponentID: "c1", Protocol: "made-up-protocol-2"},
	}})
	if acc != 1 || rej != 2 {
		t.Fatalf("accepted %d rejected %d, want only the http hit", acc, rej)
	}
	st, _ := r.Status("edge-a")
	if len(st.Components["c1"].ByProtocol) != 1 {
		t.Fatalf("by protocol = %v, want http alone", st.Components["c1"].ByProtocol)
	}
	if !st.Components["c1"].LastAt.Equal(at(100)) {
		t.Fatalf("last hit at %v, want the server's time", st.Components["c1"].LastAt)
	}

	big := collection.SimHitBatch{}
	for i := 0; i < MaxHitsPerBatch+10; i++ {
		big.Hits = append(big.Hits, collection.SimHit{ComponentID: "c1", Protocol: "tcp"})
	}
	acc, rej = r.Report("edge-a", big)
	if acc != MaxHitsPerBatch || rej != 10 {
		t.Fatalf("oversized batch: accepted %d rejected %d, want the cap", acc, rej)
	}
}

// A component keeps the time it was first handed over across pulls, and a
// new one takes the time of the pull that first lists it.
func TestListedSinceIsTheFirstHandover(t *testing.T) {
	r := New()
	r.now = func() time.Time { return at(0) }
	r.Pulled("n", collection.SimCapabilities{}, []string{"a"})
	r.now = func() time.Time { return at(10) }
	r.Pulled("n", collection.SimCapabilities{}, []string{"a", "b"})
	st, _ := r.Status("n")
	if !st.ListedSince["a"].Equal(at(0)) || !st.ListedSince["b"].Equal(at(10)) || !st.Listed["b"] {
		t.Fatalf("listed since = %v", st.ListedSince)
	}
	r.Pulled("n", collection.SimCapabilities{}, []string{"b"})
	if st, _ := r.Status("n"); st.Listed["a"] {
		t.Fatal("a component no longer handed over still reads listed")
	}
}

func TestRegistryForgetDropsAOutpost(t *testing.T) {
	r := New()
	r.now = func() time.Time { return at(0) }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	r.Pulled("edge-b", collection.SimCapabilities{}, []string{"c2"})

	r.Forget("edge-a")
	r.Forget("never-pulled") // forgetting an unknown outpost is a no-op

	if got := r.Outposts(); len(got) != 1 || got[0] != "edge-b" {
		t.Fatalf("Outposts() = %v, want [edge-b]", got)
	}
	if _, ok := r.Status("edge-a"); ok {
		t.Fatal("Status still answers for a forgotten outpost")
	}
	if acc, rej := r.Report("edge-a", collection.SimHitBatch{Hits: []collection.SimHit{{ComponentID: "c1", Protocol: "http"}}}); acc != 0 || rej != 1 {
		t.Fatalf("a forgotten outpost's report: accepted %d rejected %d, want 0 and 1", acc, rej)
	}
}

func TestRegistryAgesOutASilentOutpost(t *testing.T) {
	r := New()
	now := at(0)
	r.now = func() time.Time { return now }
	r.Pulled("silent", collection.SimCapabilities{}, []string{"c1"})
	r.Pulled("reports", collection.SimCapabilities{}, []string{"c2"})

	now = at(int(SilenceTTL/time.Second) - 1)
	if got := r.Outposts(); len(got) != 2 {
		t.Fatalf("inside the TTL Outposts() = %v, want both", got)
	}
	// A report is hearing from the simulator: it keeps the outpost listed
	// without moving its pull time.
	r.Report("reports", collection.SimHitBatch{Serving: []string{"c2"}})

	now = at(int(SilenceTTL/time.Second) + 1)
	if got := r.Outposts(); len(got) != 1 || got[0] != "reports" {
		t.Fatalf("past the TTL Outposts() = %v, want [reports]", got)
	}
	if _, ok := r.Status("silent"); ok {
		t.Fatal("Status still answers for an outpost silent past the TTL")
	}
	if st, ok := r.Status("reports"); !ok || !st.LastSeen.Equal(at(0)) {
		t.Fatalf("a report moved the pull time: %+v %v", st, ok)
	}

	now = at(2*int(SilenceTTL/time.Second) + 2)
	if got := r.Outposts(); len(got) != 0 {
		t.Fatalf("an outpost silent again past the TTL stays listed: %v", got)
	}
}

func TestRegistryTakesAOutpostBackAfterEviction(t *testing.T) {
	r := New()
	now := at(0)
	r.now = func() time.Time { return now }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	r.Report("edge-a", collection.SimHitBatch{Serving: []string{"c1"}, Hits: []collection.SimHit{{ComponentID: "c1", Protocol: "http"}}})

	now = at(int(SilenceTTL/time.Second) + 1)
	if len(r.Outposts()) != 0 {
		t.Fatal("outpost not evicted")
	}
	r.Pulled("edge-a", collection.SimCapabilities{LowPorts: true}, []string{"c1"})

	st, ok := r.Status("edge-a")
	if !ok || !st.Capabilities.LowPorts || !st.LastSeen.Equal(now) {
		t.Fatalf("after re-pull: %+v %v", st, ok)
	}
	if len(st.Components) != 0 || len(st.Serving) != 0 {
		t.Fatalf("the re-pulled outpost carries old state: %+v", st)
	}
	if got := r.Outposts(); len(got) != 1 {
		t.Fatalf("Outposts() = %v, want [edge-a]", got)
	}
}

// The simulator reports each component's faults with every batch, as a whole
// account: the hub keeps what is held off its default, since when (the time
// the hub first heard it, kept while the same value holds), and drops it the
// batch the simulator stops reporting it. A component the outpost was not handed
// cannot report one.
func TestRegistryKeepsFaultsAndWhenTheyBegan(t *testing.T) {
	r := New()
	now := at(0)
	r.now = func() time.Time { return now }
	r.Pulled("edge-a", collection.SimCapabilities{}, []string{"c1"})
	off := collection.SimFault{Path: "status.device.power", Value: "off", Default: "on"}

	r.Report("edge-a", collection.SimHitBatch{Faults: map[string][]collection.SimFault{"c1": {off}, "c9": {off}}})
	st, _ := r.Status("edge-a")
	if got := st.Faults["c1"]; len(got) != 1 || got[0].Path != off.Path || got[0].Value != "off" || got[0].Default != "on" || !got[0].Since.Equal(at(0)) {
		t.Fatalf("c1 faults = %+v", got)
	}
	if _, ok := st.Faults["c9"]; ok {
		t.Fatal("a fault on an unlisted component was recorded")
	}

	now = at(30)
	r.Report("edge-a", collection.SimHitBatch{Faults: map[string][]collection.SimFault{"c1": {off}}})
	st, _ = r.Status("edge-a")
	if !st.Faults["c1"][0].Since.Equal(at(0)) {
		t.Fatalf("since moved to %v while the same fault held", st.Faults["c1"][0].Since)
	}

	now = at(60)
	r.Report("edge-a", collection.SimHitBatch{})
	st, _ = r.Status("edge-a")
	if len(st.Faults["c1"]) != 0 {
		t.Fatalf("a fault the simulator stopped reporting stayed: %+v", st.Faults["c1"])
	}
}
