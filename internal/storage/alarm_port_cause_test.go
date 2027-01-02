package storage_test

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The rule connected-component-down (#4166, ADR-4166) on every path that writes
// a root: a component's outage that has a cause explains link down on the port
// the component is plugged into.

// wire makes the components named and connects each as "component < provider
// kind port" says.
func (r *causeRig) wire(t *testing.T, links ...string) {
	t.Helper()
	for _, l := range links {
		f := strings.Fields(l)
		for _, n := range []string{f[0], f[2]} {
			if r.comps[n] != "" {
				continue
			}
			c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n}, r.all, r.all, r.all, r.all, r.all)
			if err != nil {
				t.Fatal(err)
			}
			r.comps[n] = c.ID
		}
		if _, err := storagetest.Connect(r.ctx, r.gw, "", f[0], storagetest.Link{Upstream: f[2], Kind: f[3], Port: f[4]}, r.all); err != nil {
			t.Fatal(err)
		}
	}
}

// panelOnStrip is a panel on port ge1 of sw-1, fed by strip-1.
func panelOnStrip(t *testing.T) *causeRig {
	t.Helper()
	r := newCauseRig(t)
	r.wire(t, "panel-1 < sw-1 "+connection.KindNetworkLink+" ge1", "panel-1 < strip-1 "+connection.KindPowerCord+" 1")
	return r
}

// dark has a port of a switch lose its link, and returns the alarm.
func (r *causeRig) dark(t *testing.T, sw, port string) *storage.Alarm {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comps[sw],
		Key: storage.PortLinkKey, Instance: port, Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	as, err := r.gw.ListAlarms(r.ctx, sw, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if as[i].RaisedByRule != nil && *as[i].RaisedByRule == storage.PortLinkRule && strings.Contains(as[i].DedupKey, port) {
			return &as[i]
		}
	}
	t.Fatalf("%s opened no alarm for port %s", sw, port)
	return nil
}

// failsAs opens one alarm by its short name: a component, or "switch:port".
func (r *causeRig) failsAs(t *testing.T, what string) *storage.Alarm {
	t.Helper()
	if sw, port, ok := strings.Cut(what, ":"); ok {
		return r.dark(t, sw, port)
	}
	return r.down(t, what)
}

// under holds each alarm to the alarm it must name as its root, by short name,
// "" for a root of its own.
func (r *causeRig) under(t *testing.T, when string, open map[string]*storage.Alarm, want map[string]string) {
	t.Helper()
	name := map[string]string{"": ""}
	for n, a := range open {
		name[a.ID] = n
	}
	for _, n := range slices.Sorted(maps.Keys(want)) {
		a := r.alarm(t, open[n].ComponentName, open[n].ID)
		root := ""
		if a.Caused() {
			root = a.RootAlarmID
		}
		if name[root] != want[n] || name[root] == "" && root != "" {
			t.Errorf("%s: %s is under %q (%s), want %q", when, n, name[root], root, want[n])
		}
	}
}

// A strip dies: one alarm is told, in whatever order the three open.
func TestADeadStripExplainsThePortItsLoadIsOn(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{
		{"strip-1", "panel-1", "sw-1:ge1"}, {"strip-1", "sw-1:ge1", "panel-1"}, {"panel-1", "strip-1", "sw-1:ge1"},
		{"panel-1", "sw-1:ge1", "strip-1"}, {"sw-1:ge1", "strip-1", "panel-1"}, {"sw-1:ge1", "panel-1", "strip-1"},
	} {
		t.Run(strings.Join(order, " "), func(t *testing.T) {
			t.Parallel()
			r := panelOnStrip(t)
			open := map[string]*storage.Alarm{}
			for _, n := range order {
				open[n] = r.failsAs(t, n)
			}
			want := map[string]string{"strip-1": "", "panel-1": "strip-1", "sw-1:ge1": "strip-1"}
			r.under(t, "as they open", open, want)
			port := r.alarm(t, "sw-1", open["sw-1:ge1"].ID)
			if c := port.Cause; c == nil || c.AlarmID != open["panel-1"].ID || c.RuleName != "connected-component-down" || c.ViaName != "panel-1" || c.Protocol != "network" || c.Port != "ge1" {
				t.Errorf("the port's cause = %+v, want the panel on ge1 by connected-component-down", c)
			}
			sent := r.sent(t)
			if sent[open["strip-1"].ID] == 0 || sent[open["panel-1"].ID] != 0 || sent[open["sw-1:ge1"].ID] != 0 {
				t.Errorf("sent %v, want the strip's alarm %s alone", sent, open["strip-1"].ID)
			}
			r.sweep(t)
			r.sweep(t)
			r.under(t, "after two sweeps", open, want)
			if sent := r.sent(t); len(sent) != 0 {
				t.Errorf("the sweeps told people of %v", sent)
			}
		})
	}
}

// A pulled cable, and a panel that stops by itself: the port stays the root.
func TestAPortStaysTheRootOfWhatNothingElseExplains(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"sw-1:ge1", "panel-1"}, {"panel-1", "sw-1:ge1"}} {
		r := panelOnStrip(t)
		open := map[string]*storage.Alarm{}
		for _, n := range order {
			open[n] = r.failsAs(t, n)
		}
		r.sweep(t)
		r.under(t, strings.Join(order, " "), open, map[string]string{"sw-1:ge1": "", "panel-1": "sw-1:ge1"})
	}
}

// A panel with two supplies whose cable is pulled while one strip is dead: the
// other strip still fed it, so its port stays a root and is told. With that
// strip down too, the strips explain it.
func TestAPortStaysTheRootWhileAnotherStripFeedsItsLoad(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"strip-1", "panel-1", "sw-1:ge1"}, {"sw-1:ge1", "panel-1", "strip-1"}} {
		r := panelOnStrip(t)
		r.wire(t, "panel-1 < strip-2 "+connection.KindPowerCord+" 1")
		open := map[string]*storage.Alarm{}
		for _, n := range order {
			open[n] = r.failsAs(t, n)
		}
		r.under(t, "one strip of two", open, map[string]string{"strip-1": "", "panel-1": "strip-1", "sw-1:ge1": ""})
		if sent := r.sent(t); sent[open["sw-1:ge1"].ID] == 0 {
			t.Errorf("%v: sent %v, want the port told", order, sent)
		}
		open["strip-2"] = r.down(t, "strip-2")
		r.under(t, "both strips", open, map[string]string{"panel-1": "strip-1", "sw-1:ge1": "strip-1"})
	}
}

// The strip is plugged into the same switch: its port is the root, and the
// panel's port, an alarm on the same switch, goes under it.
func TestAStripOnTheSameSwitchPutsOnePortUnderAnother(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"strip-1", "panel-1", "sw-1:ge1", "sw-1:ge9"}, {"sw-1:ge9", "sw-1:ge1", "strip-1", "panel-1"}, {"sw-1:ge1", "panel-1", "strip-1", "sw-1:ge9"}} {
		r := panelOnStrip(t)
		r.wire(t, "strip-1 < sw-1 "+connection.KindNetworkLink+" ge9")
		open := map[string]*storage.Alarm{}
		for _, n := range order {
			open[n] = r.failsAs(t, n)
		}
		r.sweep(t)
		r.under(t, strings.Join(order, " "), open, map[string]string{"sw-1:ge9": "", "strip-1": "sw-1:ge9", "panel-1": "sw-1:ge9", "sw-1:ge1": "sw-1:ge9"})
	}
}

// The panel's alarm gets its cause when its raise is delivered, since the
// strip's had not committed when it opened. The sweep then asks its port.
func TestADeliveryThatFindsALoadsCauseReachesItsPort(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"panel-1", "strip-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	// As the two would stand had neither seen the strip's.
	if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = null, cause_alarm_id = null, correlation_rule_id = null, cause_component_id = null, cause_protocol = null, cause_port = null
		where id = any($1::uuid[])`, []string{open["panel-1"].ID, open["sw-1:ge1"].ID}); err != nil {
		t.Fatal(err)
	}
	// The port was told before.
	if _, err := r.conn.Exec(r.ctx, `update notification set status = 'sent' where alarm_id = $1::uuid`, open["sw-1:ge1"].ID); err != nil {
		t.Fatal(err)
	}
	r.sent(t)
	r.under(t, "once delivered", open, map[string]string{"panel-1": "strip-1"})
	r.sweep(t)
	r.under(t, "after a sweep", open, map[string]string{"panel-1": "strip-1", "sw-1:ge1": "strip-1"})
}

// The port's row is held when the strip's outage would take it in. The next
// sweep asks again.
func TestAPortHeldWhileItsLoadMovesIsAskedAgain(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.bound(t, "strip-1")
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.sent(t)
	r.whileHeld(t, func() { open["strip-1"] = r.fails(t, "strip-1") }, open["sw-1:ge1"])
	r.sweep(t)
	r.under(t, "after a sweep", open, map[string]string{"strip-1": "", "panel-1": "strip-1", "sw-1:ge1": "strip-1"})
}

// The strip comes back and the panel stays down with its port: one alarm is
// told, and the other is grouped under it, never each under the other.
func TestWhenTheStripRecoversOneOfTheTwoIsTold(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.sent(t)
	readsReachable(t, r.ctx, r.gw, "strip-1", "up")
	for i := range 4 {
		if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(time.Duration(i+1)*10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	told := r.sent(t)
	panel, port := r.alarm(t, "panel-1", open["panel-1"].ID), r.alarm(t, "sw-1", open["sw-1:ge1"].ID)
	if port.Caused() || !panel.Caused() || panel.RootAlarmID != port.ID || told[port.ID] == 0 || told[panel.ID] != 0 {
		t.Errorf("the panel is under %q, the port under %q, told %v: want the panel under its port and the port told", panel.RootAlarmID, port.RootAlarmID, told)
	}
}

// The panel's cord to the strip is taken off the record: the port is the root
// again, and told.
func TestTakingACordAwayAsksThePortAgain(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.sent(t)
	r.unplug(t, "panel-1", connection.KindPowerCord, "strip-1")
	r.under(t, "without its cord", open, map[string]string{"strip-1": "", "sw-1:ge1": "", "panel-1": "sw-1:ge1"})
	if sent := r.sent(t); sent[open["sw-1:ge1"].ID] == 0 || sent[open["panel-1"].ID] != 0 {
		t.Errorf("sent %v, want the port told alone", sent)
	}
}

// The panel leaves a port something else is still on, so the port's alarm stays
// open, and nothing the panel says explains it any more.
func TestAPortIsAskedAgainWhenItsCauseIsUnplugged(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.wire(t, "phone-1 < sw-1 "+connection.KindNetworkLink+" ge1")
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.under(t, "plugged in", open, map[string]string{"sw-1:ge1": "strip-1"})
	r.sent(t)
	r.unplug(t, "panel-1", connection.KindNetworkLink, "sw-1")
	r.under(t, "unplugged", open, map[string]string{"strip-1": "", "sw-1:ge1": "", "panel-1": "strip-1"})
	if sent := r.sent(t); sent[open["sw-1:ge1"].ID] == 0 {
		t.Errorf("sent %v, want the port told", sent)
	}
}

// The panel is deleted, and its alarm and connections with it. The port's alarm
// stays open for the phone on the same port, and nothing explains it any more.
func TestAPortIsAskedAgainWhenItsCauseIsDeleted(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.wire(t, "phone-1 < sw-1 "+connection.KindNetworkLink+" ge1")
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.under(t, "plugged in", open, map[string]string{"sw-1:ge1": "strip-1"})
	r.sent(t)
	mustExec(t, r.conn, `delete from component where name = 'panel-1'`)
	for range 3 {
		r.sweep(t)
	}
	r.under(t, "deleted", open, map[string]string{"strip-1": "", "sw-1:ge1": ""})
	if sent := r.sent(t); sent[open["sw-1:ge1"].ID] == 0 {
		t.Errorf("sent %v, want the port told", sent)
	}
}

// unplug takes a connection off the record and sweeps.
func (r *causeRig) unplug(t *testing.T, comp, kind, from string) {
	t.Helper()
	if err := storagetest.Disconnect(r.ctx, r.gw, "", comp, kind, from, r.all); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		r.sweep(t)
	}
}

// Two components share a port. The one that is fed by the strip explains it, and
// what was under the port follows the port to the strip.
func TestWhatIsUnderAPortFollowsIt(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.wire(t, "phone-1 < sw-1 "+connection.KindNetworkLink+" ge1")
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"sw-1:ge1", "phone-1", "panel-1", "strip-1"} {
		open[n] = r.failsAs(t, n)
	}
	r.sweep(t)
	r.sweep(t)
	r.under(t, "after two sweeps", open, map[string]string{"strip-1": "", "panel-1": "strip-1", "sw-1:ge1": "strip-1", "phone-1": "strip-1"})
}

// Switched off, the rule links nothing and the port is told as before.
func TestWithTheRuleOffAPortIsTold(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.enable(t, "connected-component-down", false)
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	r.under(t, "the rule is off", open, map[string]string{"strip-1": "", "panel-1": "strip-1", "sw-1:ge1": ""})
	if sent := r.sent(t); sent[open["sw-1:ge1"].ID] == 0 {
		t.Errorf("sent %v, want the port told", sent)
	}
}

// A port that stands alone says why, naming what is plugged into it, and only to
// a reader who may open that.
func TestAPortSaysWhyItStandsAlone(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.wire(t, "panel-1 < strip-2 "+connection.KindPowerCord+" 1")
	r.down(t, "strip-1")
	panel, port := r.down(t, "panel-1"), r.dark(t, "sw-1", "ge1")
	ask := func(read scope.Set) storage.CorrelationVerdict {
		t.Helper()
		_, vs, err := r.gw.ExplainAlarm(r.ctx, r.comps["sw-1"], port.ID, read)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			if v.RuleName == "connected-component-down" {
				return v
			}
		}
		t.Fatalf("no verdict of connected-component-down in %+v", vs)
		return storage.CorrelationVerdict{}
	}
	if v := ask(r.all); v.Failed != correlate.MissCaused || v.UpstreamName != "panel-1" || v.AlarmID != panel.ID || v.Protocol != "network" || v.Port != "ge1" {
		t.Errorf("the port says %+v, want caused, by the panel on ge1", v)
	}
	if v := ask(scope.Set{IDs: []string{r.comps["sw-1"]}}); v.Failed != correlate.MissRelationship || v.UpstreamID != "" || v.AlarmID != "" || v.Port != "" {
		t.Errorf("a reader of the switch alone is told %+v", v)
	}
}

// What a round reads is enough: over random fleets, every alarm raised on its
// own, the database gives the roots the chooser gives when it sees the whole
// fleet at once.
func TestARoundReadsAllThatDecidesARoot(t *testing.T) {
	t.Parallel()
	fleets := 150
	if testing.Short() {
		fleets = 30
	}
	r := newCauseRig(t)
	var rules []correlate.Rule
	all, err := r.gw.ListCorrelationRules(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		rules = append(rules, correlate.Rule{ID: x.ID, Name: x.Name, Shipped: true, Event: x.Event[0].SampleKey, Related: x.Related[0].SampleKey, Effect: x.Related[0].AlarmEffect,
			Protocols: x.Relationship.Protocols, SamePort: x.Event[0].SamePort || x.Related[0].SamePort, TimeLimit: x.TimeLimit,
			Downstream: x.Relationship.Side == "downstream", Caused: x.Related[0].Caused != nil && *x.Related[0].Caused})
	}
	ports := 0
	for seed := range int64(fleets) {
		ports += r.fleet(t, seed, rules)
	}
	if ports < fleets/10 {
		t.Errorf("%d ports went under another alarm: the fleets prove too little", ports)
	}
}

// fleet builds one random fleet and opens its alarms, and returns how many ports
// got a root.
func (r *causeRig) fleet(t *testing.T, seed int64, rules []correlate.Rule) int {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	n := 4 + rng.Intn(4)
	ids := make([]string, n)
	for i := range ids {
		if err := r.conn.QueryRow(r.ctx, `insert into component (name, product_id) select $1, (select id from product limit 1) returning id::text`,
			fmt.Sprintf("fleet-%d-%d", seed, i)).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	var edges []correlate.Edge
	had := map[string]bool{}
	for i := 1; i < n; i++ {
		for range 1 + rng.Intn(3) {
			j := rng.Intn(i)
			e := correlate.Edge{Dependent: ids[i], Upstream: ids[j], Protocol: []string{"network", "network", "ac_power"}[rng.Intn(3)], Port: []string{"p1", "p2"}[rng.Intn(2)]}
			kind := map[string]string{"network": connection.KindNetworkLink, "ac_power": connection.KindPowerCord}[e.Protocol]
			if key := e.Dependent + e.Upstream + kind; had[key] {
				continue
			} else {
				had[key] = true
			}
			if _, err := storagetest.Connect(r.ctx, r.gw, "", fmt.Sprintf("fleet-%d-%d", seed, i),
				storagetest.Link{Upstream: fmt.Sprintf("fleet-%d-%d", seed, j), Kind: kind, Port: e.Port}, r.all); err != nil {
				t.Fatal(err)
			}
			edges = append(edges, e)
		}
	}
	type open struct {
		comp, key, port string
	}
	var opens []open
	for i := range ids {
		if rng.Intn(4) > 0 {
			opens = append(opens, open{ids[i], correlate.ReachableKey, ""})
		}
	}
	dark := map[open]bool{}
	for _, e := range edges {
		if o := (open{e.Upstream, correlate.LinkKey, e.Port}); e.Protocol == "network" && !dark[o] && rng.Intn(4) > 0 {
			dark[o] = true
			opens = append(opens, o)
		}
	}
	rng.Shuffle(len(opens), func(i, j int) { opens[i], opens[j] = opens[j], opens[i] })
	// All noticed within the notice gap, over more than it, or over longer than
	// the rules' time limit.
	span := []int{240, 700, 2400}[seed%3]
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	var alarms []correlate.Alarm
	name := map[string]string{"": ""}
	for k, o := range opens {
		since, rule, effect := start.Add(time.Duration(k*span/len(opens))*time.Second), "reachability-lost", correlate.EffectOutage
		dedup := "':tcp'"
		if o.port != "" {
			rule, effect, dedup = storage.PortLinkRule, "", "':"+o.port+"'"
		}
		a := correlate.Alarm{Component: o.comp, Key: o.key, Instance: o.port, Since: since, Effect: effect}
		if err := r.conn.QueryRow(r.ctx, `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id, raised_at)
			select 'component', $1::uuid, r.severity, 'down', 'rule:' || r.id || `+dedup+`, r.id, $3 from component_event_rule r where r.name = $2 and r.namespace = 'builtin' returning id::text`,
			o.comp, rule, since).Scan(&a.ID); err != nil {
			t.Fatal(err)
		}
		name[a.ID] = fmt.Sprintf("%d%s", slices.Index(ids, o.comp), cmp.Or(o.port, "-"))
		if err := r.gw.ExportRootRound(r.ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		alarms = append(alarms, a)
		var adopt []string
		for _, b := range alarms[:k] {
			adopt = append(adopt, b.ID)
		}
		d := correlate.Decide(correlate.Round{Rules: rules, Edges: edges, Alarms: alarms, Raised: []string{a.ID}, Adopt: adopt, Adopting: true})
		for i := range alarms {
			for _, m := range []map[string]correlate.Rooting{d.Raised, d.Adopted} {
				if at, ok := m[alarms[i].ID]; ok {
					alarms[i].Root, alarms[i].Named, alarms[i].Cause = at.Root, at.Root, at.Cause
				}
			}
		}
	}
	for range 4 {
		if err := r.gw.ExportRecheckRoots(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	ports := 0
	for _, a := range alarms {
		var root, cause string
		if err := r.conn.QueryRow(r.ctx, `select coalesce(root_alarm_id::text, ''), coalesce(cause_alarm_id::text, '') from alarm where id = $1::uuid`, a.ID).Scan(&root, &cause); err != nil {
			t.Fatal(err)
		}
		if root != a.Root || cause != a.Cause.Alarm {
			var said []string
			for _, e := range edges {
				said = append(said, fmt.Sprintf("%d<%d %s %s", slices.Index(ids, e.Dependent), slices.Index(ids, e.Upstream), e.Protocol, e.Port))
			}
			var order []string
			for _, x := range alarms {
				order = append(order, name[x.ID])
			}
			t.Errorf("seed %d: %s names root %q by %q, want %q by %q; edges %v, opened %v", seed, name[a.ID], name[root], name[cause], name[a.Root], name[a.Cause.Alarm], said, order)
		}
		if a.Instance != "" && root != "" {
			ports++
		}
	}
	return ports
}
