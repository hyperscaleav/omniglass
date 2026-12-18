package devseed_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every alarm in the lab fleet keeps the root it had before the root chooser
// became one function (#3632). The corporate lab at 20 systems is seeded,
// with its rack's switch declared upstream of what it reaches (as accepted
// switch-port proposals declare it), and driven through the outages the lab
// shows: a PDU dark under the displays it feeds, a switch going down under
// alarms already open, a switch port going dark under what is plugged into
// it, a PDU, the switch it powers and what the switch reaches all down at
// once, a hand-raised alarm under an open outage, which stands alone since no
// rule says what it is about (#3737), the training room's routing fault, whose
// system rule explains the no-picture rule, and a PDU outlet switched off on
// purpose, which holds what it feeds. Each phase records the root of every
// alarm it raised, as "<owner> <rule>" ("" for a root), and but for the
// hand-raised alarm the record is the one the chooser kept before it was one
// function. A root is named by owner and rule, not instance: alarms raised on
// one component's endpoints in one round are equal in age, and which of them
// the others name is the tie-break on id.
func TestTheLabFleetsAlarmsKeepTheirRoots(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds the lab fleet and drives its outages")
	}
	r := newRootRig(t)
	room, train := "hq-divisible-conference-1", "hq-training-room-1"
	c := func(slot string) string { return room + "-" + slot + "-1" }
	pdu, sw := c("power"), c("network-switch")
	fed := []string{c("video-bar"), c("codec"), c("main-display"), room + "-main-display-2", c("dsp"), c("control-system"), c("amplifier")}
	// The rack's switch reaches the room's network devices, port by port, and
	// is itself powered from the PDU's fourth outlet.
	for port, dep := range map[string]string{"ge1": c("display-endpoint"), "ge2": c("touch-control"), "ge3": c("scheduling-panel"), "ge4": c("people-counter"), "ge5": c("camera")} {
		r.relate(t, "connection", sw, port, dep)
	}
	r.relate(t, "power", pdu, "4", sw)

	got := map[string]map[string]string{}

	// A PDU dark under what it feeds: every alarm raised in one round.
	from := r.now(t)
	r.reach(t, "down", append([]string{pdu}, fed...)...)
	r.sweep(t)
	// A hand-raised alarm on a fed component, while its PDU is out: nothing
	// defines what caused it.
	r.raise(t, c("codec"), "hand-check")
	got["pdu under its displays"] = r.roots(t, from)
	r.reach(t, "up", append([]string{pdu}, fed...)...)
	r.clearHand(t, c("codec"), "hand-check")

	// A switch going down under alarms already open: it adopts them.
	from = r.now(t)
	r.reach(t, "down", c("display-endpoint"), c("touch-control"), c("scheduling-panel"))
	r.sweep(t)
	r.reach(t, "down", sw)
	r.sweep(t)
	got["switch adopts what it reaches"] = r.roots(t, from)
	r.reach(t, "up", sw, c("display-endpoint"), c("touch-control"), c("scheduling-panel"))

	// A switch port going dark under what is plugged into it: the port's
	// alarm roots it, and nothing on another port.
	from = r.now(t)
	r.link(t, sw, "ge2", "down")
	r.reach(t, "down", c("touch-control"), c("people-counter"))
	r.sweep(t)
	got["a dark port"] = r.roots(t, from)
	r.link(t, sw, "ge2", "up")
	r.reach(t, "up", c("touch-control"), c("people-counter"))

	// A PDU's outlet going off by itself under what it powers: the outlet's
	// alarm roots it, and nothing on another outlet (#3634).
	from = r.now(t)
	r.outlet(t, pdu, "3", "off")
	r.reach(t, "down", c("amplifier"), sw)
	r.sweep(t)
	got["a dark outlet"] = r.roots(t, from)
	r.outlet(t, pdu, "3", "on")
	r.reach(t, "up", c("amplifier"), sw)

	// A PDU, the switch it powers and what the switch reaches, all down in
	// one round: the chain names one root.
	from = r.now(t)
	r.reach(t, "down", pdu, sw, c("display-endpoint"), c("camera"), c("amplifier"))
	r.sweep(t)
	got["a chain in one round"] = r.roots(t, from)
	r.reach(t, "up", pdu, sw, c("display-endpoint"), c("camera"), c("amplifier"))

	// The training room's routing fault: the control processor sends the
	// front displays another source than the one they show, so no picture
	// and the routing mismatch both fire, and routing explains no picture.
	from = r.now(t)
	r.routingFault(t, train)
	got["routing explains no picture"] = r.roots(t, from)

	// A planned disruption: the PDU's third outlet switched off holds the
	// reachability alarm of the amplifier it feeds, which raises nothing
	// while the hold lasts, so it has no root to name.
	from = r.now(t)
	r.holdOutlet(t, pdu, 3, c("amplifier"))
	r.reach(t, "down", c("amplifier"))
	r.sweep(t)
	got["a held outlet"] = r.roots(t, from)
	r.reach(t, "up", c("amplifier"))

	want := map[string]map[string]string{
		"pdu under its displays": {
			c("amplifier") + " reachability-lost":      pdu + " reachability-lost",
			c("codec") + " hand":                       "",
			c("codec") + " reachability-lost":          pdu + " reachability-lost",
			c("control-system") + " reachability-lost": pdu + " reachability-lost",
			c("dsp") + " reachability-lost":            pdu + " reachability-lost",
			c("main-display") + " reachability-lost":   pdu + " reachability-lost",
			room + "-main-display-2 reachability-lost": pdu + " reachability-lost",
			c("video-bar") + " reachability-lost":      pdu + " reachability-lost",
			pdu + " reachability-lost":                 "",
		},
		"switch adopts what it reaches": {
			c("display-endpoint") + " reachability-lost": sw + " reachability-lost",
			c("scheduling-panel") + " reachability-lost": sw + " reachability-lost",
			c("touch-control") + " reachability-lost":    sw + " reachability-lost",
			sw + " reachability-lost":                    "",
		},
		"a dark port": {
			c("people-counter") + " reachability-lost": "",
			c("touch-control") + " reachability-lost":  sw + " port-link-down",
			sw + " port-link-down":                     "",
		},
		"a dark outlet": {
			c("amplifier") + " reachability-lost": pdu + " " + storage.OutletRule,
			sw + " reachability-lost":             "",
			pdu + " " + storage.OutletRule:        "",
		},
		"a chain in one round": {
			c("amplifier") + " reachability-lost":        pdu + " reachability-lost",
			c("camera") + " reachability-lost":           pdu + " reachability-lost",
			c("display-endpoint") + " reachability-lost": pdu + " reachability-lost",
			pdu + " reachability-lost":                   "",
			sw + " reachability-lost":                    pdu + " reachability-lost",
		},
		"routing explains no picture": {
			train + " no-picture-front-display": train + " routing-front-display",
			train + " routing-front-display":    "",
		},
		"a held outlet": {},
	}
	t.Logf("%d alarms raised across the phases", r.raised(t))
	for _, phase := range slices.Sorted(maps.Keys(want)) {
		if !maps.Equal(got[phase], want[phase]) {
			t.Errorf("%s: roots\n%s\nwant\n%s", phase, show(got[phase]), show(want[phase]))
		}
	}
}

func show(m map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "  %s -> %q\n", k, m[k])
	}
	return b.String()
}

// rootRig is the corporate lab at 20 systems with its endpoints placed on
// each site's outpost.
type rootRig struct {
	ctx       context.Context
	gw        *storage.PG
	conn      *pgx.Conn
	all       scope.Set
	ids       map[string]string   // component id by name
	endpoints map[string][]string // a component's endpoints, by its name
	clock     time.Time
}

func newRootRig(t *testing.T) *rootRig {
	t.Helper()
	ctx, gw, conn := openSeededGateway(t)
	return rootRigOn(t, ctx, gw, conn)
}

// rootRigOn seeds the corporate lab through gw.
func rootRigOn(t *testing.T, ctx context.Context, gw *storage.PG, conn *pgx.Conn) *rootRig {
	t.Helper()
	p := corporatePlan(t, 20)
	outpostOf := func(site string) string { return "edge-" + site }
	var names []string
	for _, s := range p.Sites {
		names = append(names, outpostOf(s.Name))
	}
	planOutposts(t, ctx, gw, names...)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, OutpostFor: outpostOf}); err != nil {
		t.Fatal(err)
	}
	r := &rootRig{ctx: ctx, gw: gw, conn: conn, all: scope.Set{All: true}, ids: map[string]string{}, endpoints: map[string][]string{}}
	rows, err := conn.Query(ctx, `select c.name, c.id::text, coalesce(e.name, '') from component c left join endpoint e on e.component = c.id order by c.name, e.name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, id, ep string
		if err := rows.Scan(&name, &id, &ep); err != nil {
			t.Fatal(err)
		}
		r.ids[name] = id
		if ep != "" {
			r.endpoints[name] = append(r.endpoints[name], ep)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return r
}

// now is a moment after every alarm raised so far: the phase that follows
// raises its alarms after it.
func (r *rootRig) now(t *testing.T) time.Time {
	t.Helper()
	var now time.Time
	if err := r.conn.QueryRow(r.ctx, `select clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now
}

// relate makes a relationship on an instance of the upstream.
func (r *rootRig) relate(t *testing.T, relType, upstream, instance, downstream string) {
	t.Helper()
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: relType, Upstream: upstream, UpstreamInstance: instance,
		DownstreamKind: "component", Downstream: downstream, By: "seed"}, storage.RelationshipScopes{ComponentRead: r.all, ComponentUpdate: r.all}); err != nil {
		t.Fatalf("make a %s relationship from %s %s to %s: %v", relType, upstream, instance, downstream, err)
	}
}

// reach lands, in one outpost tick, every endpoint of each component reading
// value, a moment after the last tick.
func (r *rootRig) reach(t *testing.T, value string, comps ...string) {
	t.Helper()
	r.clock = later(r.clock)
	b := storage.IngestBatch{BatchID: fmt.Sprintf("reach-%d", r.clock.UnixNano()), Writer: storage.PushWriter()}
	for _, comp := range comps {
		eps := r.endpoints[comp]
		if len(eps) == 0 {
			t.Fatalf("%s has no endpoint to read %s", comp, value)
		}
		for _, ep := range eps {
			b.Groups = append(b.Groups, storage.IngestGroup{TaskID: comp + "/" + ep, Writer: storage.OutpostWriter(r.ids[comp], ep),
				Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[comp], Key: probekeys.EndpointReachable,
					Instance: ep, Value: value, Source: ep, TS: r.clock}}})
		}
	}
	res, err := r.gw.LandBatch(r.ctx, b)
	if err != nil || !res.Landed || len(res.Refused) > 0 {
		t.Fatalf("land %s on %v: %+v %v", value, comps, res, err)
	}
}

// outage has the probe of each component read down, one after another, and its
// "Reachability lost" alarm open: what one component's outage causes on
// another (ADR-3737). These components have no endpoint, through
// which the shipped rule reaches a component, so it is bound to each.
func (r *rootRig) outage(t *testing.T, comps ...string) {
	t.Helper()
	for _, comp := range comps {
		id := r.idOf(t, comp)
		if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", "reachability-lost", storage.EventRuleBindingSpec{Component: comp, VariableRead: r.all}, r.all, r.all); err != nil {
			t.Fatalf("bind reachability-lost to %s: %v", comp, err)
		}
		r.clock = later(r.clock)
		if err := r.gw.InsertPropertySamples(r.ctx, storage.OutpostWriter(id, "tcp"), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: id,
			Key: probekeys.EndpointReachable, Instance: "tcp", Value: "down", TS: r.clock}}); err != nil {
			t.Fatalf("%s reads down: %v", comp, err)
		}
		r.sweep(t)
	}
}

// link lands a switch port's link state through the push lane.
func (r *rootRig) link(t *testing.T, sw, port, value string) {
	t.Helper()
	r.state(t, sw, storage.PortLinkKey, port, value)
}

// outlet lands a PDU outlet's state through the push lane.
func (r *rootRig) outlet(t *testing.T, pdu, outlet, value string) {
	t.Helper()
	r.state(t, pdu, storage.OutletStateKey, outlet, value)
}

// state lands one instance of a property of a component through the push lane.
func (r *rootRig) state(t *testing.T, comp, key, instance, value string) {
	t.Helper()
	r.clock = later(r.clock)
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[comp],
		Key: key, Instance: instance, Value: value, TS: r.clock}}); err != nil {
		t.Fatalf("%s %s %s %s: %v", comp, key, instance, value, err)
	}
}

// later is a moment past both the last one and now, so each landing is the
// newest reading of its series.
func later(last time.Time) time.Time {
	now := time.Now().UTC().Truncate(time.Millisecond)
	if !now.After(last) {
		return last.Add(time.Millisecond)
	}
	return now
}

// sweep runs the rule sweep past every pending fire's sustain: what is due
// fires there, one round.
func (r *rootRig) sweep(t *testing.T) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func (r *rootRig) raise(t *testing.T, comp, key string) {
	t.Helper()
	if _, err := r.gw.RaiseAlarm(r.ctx, "", comp, storage.AlarmSpec{Severity: "average", Message: key, DedupKey: key}); err != nil {
		t.Fatal(err)
	}
}

func (r *rootRig) clearHand(t *testing.T, comp, key string) {
	t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, `select id::text from alarm where component_id = $1::uuid and dedup_key = $2 and cleared_at is null`, r.ids[comp], key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.ClearAlarm(r.ctx, "", comp, id); err != nil {
		t.Fatal(err)
	}
}

// routingFault plants the training room's routing fault: both front displays
// on, on their expected input, showing no picture, while the control
// processor routes another source to each one's output. Both rules' sustains
// are run out, and the room evaluated.
func (r *rootRig) routingFault(t *testing.T, sys string) {
	t.Helper()
	slots, err := r.gw.EffectiveSlots(r.ctx, sys, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	var evs []storage.PropertySampleWrite
	ts := later(r.clock)
	r.clock = ts
	add := func(comp, key, instance, value string) {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.ids[comp], Key: key, Instance: instance, Value: value, TS: ts})
	}
	processor := ""
	for _, s := range slots {
		if s.Name == "control-system" && len(s.AssignedTo) > 0 {
			processor = s.AssignedTo[0]
		}
	}
	if processor == "" {
		t.Fatalf("%s has no control processor", sys)
	}
	displays := 0
	for _, s := range slots {
		if s.Name != "front-display" {
			continue
		}
		for i, d := range s.AssignedTo {
			add(d, "power-state", "", "on")
			add(d, "video-input", "", s.ExpectedInput)
			add(d, "signal-state", "", "absent")
			add(processor, "selected-source", s.RouteInstances[i], "elsewhere")
			displays++
		}
	}
	if displays == 0 {
		t.Fatalf("%s has no front display", sys)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), evs); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := r.gw.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.Exec(r.ctx, `update system_event_rule_state set since = since - interval '1 minute', due_at = null`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

// holdOutlet switches a PDU's outlet off through its switching API, delivers
// the command to the PDU's outpost, and lands what that outpost publishes for
// each endpoint of the component the outlet feeds: its gate closed with the
// command's disrupted reason.
func (r *rootRig) holdOutlet(t *testing.T, pdu string, outlet int, fed string) {
	t.Helper()
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BootstrapOwner(r.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	var actor string
	if err := r.conn.QueryRow(r.ctx, `select user_id::text from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	cmd, err := r.gw.IssueCommand(r.ctx, actor, "component", pdu, "set-outlet", "", nil, json.RawMessage(fmt.Sprintf(`{"outlet": %d, "state": "off"}`, outlet)))
	if err != nil {
		t.Fatalf("switch %s outlet %d off: %v", pdu, outlet, err)
	}
	var outpost string
	if err := r.conn.QueryRow(r.ctx, `select o.name from endpoint e join outpost o on o.user_id = e.outpost_id
		where e.component = $1::uuid limit 1`, r.ids[pdu]).Scan(&outpost); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.PendingOutpostCommands(r.ctx, outpost); err != nil {
		t.Fatal(err)
	}
	var delivered time.Time
	if err := r.conn.QueryRow(r.ctx, `select dispatched_at from command where id = $1`, cmd.ID).Scan(&delivered); err != nil {
		t.Fatalf("the outlet command's delivery: %v", err)
	}
	gate := fmt.Sprintf("disrupted %s command-%d", delivered.UTC().Format(time.RFC3339), cmd.ID)
	r.clock = later(r.clock)
	b := storage.IngestBatch{BatchID: fmt.Sprintf("hold-%d", r.clock.UnixNano()), Writer: storage.PushWriter()}
	for _, ep := range r.endpoints[fed] {
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: fed + "/" + ep, Writer: storage.OutpostWriter(r.ids[fed], ep),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[fed], Key: probekeys.EndpointRejection,
				Instance: ep, Value: gate, Source: ep, TS: r.clock}}})
	}
	if res, err := r.gw.LandBatch(r.ctx, b); err != nil || !res.Landed || len(res.Refused) > 0 {
		t.Fatalf("publish the hold on %s: %+v %v", fed, res, err)
	}
}

// raised is how many alarms the test raised.
func (r *rootRig) raised(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// roots is every alarm raised since from, by "<owner> <rule>" (a
// hand-raised one's rule is "hand"), to its root's "<owner> <rule>", "" for a
// root. The alarms one key names (one per endpoint of a component) must all
// name the same root.
func (r *rootRig) roots(t *testing.T, from time.Time) map[string]string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `
		select coalesce(c.name, s.name), coalesce(er.name, sr.name, 'hand'),
			coalesce(rc.name, rs.name, ''), coalesce(rer.name, rsr.name, case when ra.id is null then '' else 'hand' end)
		from alarm a
		left join component c on c.id = a.component_id left join system s on s.id = a.system_id
		left join component_event_rule er on er.id = a.raised_by_rule_id left join system_event_rule sr on sr.id = a.system_event_rule_id
		left join alarm ra on ra.id = a.root_alarm_id
		left join component rc on rc.id = ra.component_id left join system rs on rs.id = ra.system_id
		left join component_event_rule rer on rer.id = ra.raised_by_rule_id left join system_event_rule rsr on rsr.id = ra.system_event_rule_id
		where a.raised_at > $1`, from)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for rows.Next() {
		var owner, rule, rootOwner, rootRule string
		if err := rows.Scan(&owner, &rule, &rootOwner, &rootRule); err != nil {
			t.Fatal(err)
		}
		k, v := owner+" "+rule, ""
		if rootOwner != "" {
			v = rootOwner + " " + rootRule
		}
		if prev, ok := out[k]; ok && prev != v {
			t.Errorf("%s: its alarms name different roots, %q and %q", k, prev, v)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
