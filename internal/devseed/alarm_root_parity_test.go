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
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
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
	// The rack's switch reaches the room's network devices, port by port, as
	// the seed wired them from the simulator's own rule (#3807): the camera
	// on ge2, the touch panel on ge4, the scheduling panel on ge5 and the
	// people counter on ge6. It is itself powered from the PDU's fourth outlet.
	r.depend(t, sw, storagetest.Link{Upstream: pdu, Kind: connection.KindPowerCord, Port: "4"})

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
	r.reach(t, "down", c("people-counter"), c("touch-control"), c("scheduling-panel"))
	r.sweep(t)
	r.reach(t, "down", sw)
	r.sweep(t)
	got["switch adopts what it reaches"] = r.roots(t, from)
	r.reach(t, "up", sw, c("people-counter"), c("touch-control"), c("scheduling-panel"))

	// A switch port going dark under what is plugged into it: the port's
	// alarm roots it, and nothing on another port.
	from = r.now(t)
	r.link(t, sw, "ge4", "down")
	r.reach(t, "down", c("touch-control"), c("people-counter"))
	r.sweep(t)
	got["a dark port"] = r.roots(t, from)
	r.link(t, sw, "ge4", "up")
	r.reach(t, "up", c("touch-control"), c("people-counter"))

	// A PDU, the switch it powers and what the switch reaches, all down in
	// one round: the chain names one root.
	from = r.now(t)
	r.reach(t, "down", pdu, sw, c("people-counter"), c("camera"), c("amplifier"))
	r.sweep(t)
	got["a chain in one round"] = r.roots(t, from)
	r.reach(t, "up", pdu, sw, c("people-counter"), c("camera"), c("amplifier"))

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
	r.holdOutlet(t, pdu, "3", c("amplifier"))
	r.reach(t, "down", c("amplifier"))
	r.sweep(t)
	got["a held outlet"] = r.roots(t, from)
	r.reach(t, "up", c("amplifier"))

	// Signal links, which the seed has none of (#3752): the codec feeds the
	// main display its picture, the DSP feeds the second one its sound, and
	// the control system controls the huddle room's display, which nothing
	// else here touches. Each reports that it has no signal while what feeds it
	// is out. The control link explains none of it: it carries commands, not a
	// picture. (No amplifier here: none reports a signal of its own.)
	second, huddle := room+"-main-display-2", "hq-huddle-room-1-main-display-1"
	r.depend(t, c("main-display"), storagetest.Link{Upstream: c("codec"), Kind: connection.KindHDMICable})
	r.depend(t, second, storagetest.Link{Upstream: c("dsp"), Kind: connection.KindSpeakerWire})
	r.depend(t, huddle, storagetest.Link{Upstream: c("control-system"), Kind: connection.KindRS232Control})
	r.noSignalRule(t, c("main-display"), second, huddle)
	sources, shown := []string{c("codec"), c("dsp"), c("control-system")}, []string{c("main-display"), second, huddle}

	// What feeds them goes out first, and each display fed a picture or sound
	// names it.
	from = r.now(t)
	r.reach(t, "down", sources...)
	r.sweep(t)
	r.signal(t, "absent", shown...)
	r.sweep(t)
	got["no signal from a source that is out"] = r.roots(t, from)
	r.signal(t, "present", shown...)
	r.reach(t, "up", sources...)

	// The signal goes first, and the source's outage takes it in.
	from = r.now(t)
	r.signal(t, "absent", shown...)
	r.sweep(t)
	r.reach(t, "down", sources...)
	r.sweep(t)
	got["a source takes in what it feeds"] = r.roots(t, from)
	r.signal(t, "present", shown...)
	r.reach(t, "up", sources...)

	// The PDU above the sources is out too: the chain names the PDU.
	from = r.now(t)
	r.reach(t, "down", append([]string{pdu}, sources...)...)
	r.sweep(t)
	r.signal(t, "absent", shown...)
	r.sweep(t)
	got["no signal below a dark pdu"] = r.roots(t, from)
	r.signal(t, "present", shown...)
	r.reach(t, "up", append([]string{pdu}, sources...)...)

	// A signal that is lost while its source answers stands alone.
	from = r.now(t)
	r.signal(t, "absent", shown...)
	r.sweep(t)
	got["no signal from a source that answers"] = r.roots(t, from)
	r.signal(t, "present", shown...)

	// A port goes dark after what is plugged into it stopped answering: its
	// alarm takes that one in. A port with nothing on it raises nothing.
	from = r.now(t)
	r.reach(t, "down", c("camera"), c("scheduling-panel"))
	r.sweep(t)
	r.link(t, sw, "ge2", "down")
	r.link(t, sw, "ge99", "down")
	r.sweep(t)
	got["a port takes in what is plugged into it"] = r.roots(t, from)
	r.link(t, sw, "ge2", "up")
	r.link(t, sw, "ge99", "up")
	r.reach(t, "up", c("camera"), c("scheduling-panel"))

	// The PDU dark, and with it the codec, the video bar and the switch ports
	// they are plugged into, while the switch itself answers (#4166): one root,
	// whether the ports or the PDU are noticed first.
	codecPort, barPort := r.linkOf(t, c("codec"), sw), r.linkOf(t, c("video-bar"), sw)
	for name, portsFirst := range map[string]bool{"the ports of a dark pdu's loads, noticed first": true, "the ports of a dark pdu's loads, noticed last": false} {
		from = r.now(t)
		ports := func(value string) {
			r.link(t, sw, codecPort, value)
			r.link(t, sw, barPort, value)
		}
		if portsFirst {
			ports("down")
			r.sweep(t)
		}
		r.reach(t, "down", c("codec"), c("video-bar"))
		r.sweep(t)
		r.reach(t, "down", pdu)
		r.sweep(t)
		if !portsFirst {
			ports("down")
			r.sweep(t)
		}
		got[name] = r.roots(t, from)
		var alone int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm where component_id = $1::uuid and cleared_at is null and root_alarm_id is null`, r.ids[sw]).Scan(&alone); err != nil {
			t.Fatal(err)
		}
		if alone != 0 {
			t.Errorf("%s: %d port alarms stand alone, want none", name, alone)
		}
		ports("up")
		r.reach(t, "up", pdu, c("codec"), c("video-bar"))
	}

	// An outlet switched off on purpose darkens the codec and the switch port
	// it is plugged into: neither raises an alarm while the hold lasts.
	from = r.now(t)
	outlet, port := r.linkOf(t, c("codec"), pdu), r.linkOf(t, c("codec"), sw)
	r.holdOutlet(t, pdu, outlet, c("codec"))
	r.reach(t, "down", c("codec"))
	r.link(t, sw, port, "down")
	r.sweep(t)
	got["a held outlet and the port behind it"] = r.roots(t, from)
	r.reach(t, "up", c("codec"))
	r.link(t, sw, port, "up")

	// What each of those two commands holds, and which component's polls each
	// outpost holds while the switch does not answer.
	if want := []string{c("amplifier")}; !slices.Equal(r.held["3"], want) {
		t.Errorf("outlet 3 off holds %v, want %v", r.held["3"], want)
	}
	if want := []string{c("codec"), c("main-display"), second, c("video-bar")}; !slices.Equal(r.held[outlet], want) {
		t.Errorf("outlet %s off holds %v, want %v", outlet, r.held[outlet], want)
	}
	gated := r.gatedBy(t, sw)
	if want := []string{c("camera"), c("codec"), c("control-system"), c("people-counter"), c("scheduling-panel"), c("touch-control"), c("video-bar")}; !slices.Equal(gated, want) {
		t.Errorf("held while the switch is out: %v, want %v", gated, want)
	}

	// Links that end or move while the alarm they explain is open. Each alarm is
	// read once with its link in place and once after (#3752). First a host
	// link: the touch panel runs the people counter.
	r.depend(t, c("people-counter"), storagetest.Link{Upstream: c("touch-control"), Kind: storage.DependencyHost})
	// The name of each is the word the recorded roots use for it.
	for _, l := range []struct{ name, kind, up, down string }{
		{"host", storage.DependencyHost, c("touch-control"), c("people-counter")},
		{"power", connection.KindPowerCord, pdu, c("main-display")},
		{"path", connection.KindNetworkLink, sw, c("scheduling-panel")},
		{"signal", connection.KindSpeakerWire, c("dsp"), second},
	} {
		from = r.now(t)
		if l.name == "signal" {
			r.reach(t, "down", l.up)
			r.signal(t, "absent", l.down)
		} else {
			r.reach(t, "down", l.up, l.down)
		}
		r.sweep(t)
		got["a "+l.name+" link"] = r.roots(t, from)
		put := r.remove(t, l.down, l.kind, l.up)
		r.sweep(t)
		r.sweep(t)
		got["a "+l.name+" link removed while its alarm is open"] = r.roots(t, from)
		if l.name == "signal" {
			r.signal(t, "present", l.down)
			r.reach(t, "up", l.up)
		} else {
			r.reach(t, "up", l.up, l.down)
		}
		r.depend(t, l.down, put)
	}

	// The camera moves off a dark port, and then back onto it: first as the only
	// one plugged in there, so the port's own alarm ends with the move, and then
	// with another camera left on the port, so it stays open.
	for _, alone := range []bool{true, false} {
		with := ""
		if !alone {
			with = ", another left on it"
			r.depend(t, train+"-camera-1", storagetest.Link{Upstream: sw, Kind: connection.KindNetworkLink, Port: "ge2"})
		}
		from = r.now(t)
		r.link(t, sw, "ge2", "down")
		r.reach(t, "down", c("camera"))
		r.sweep(t)
		r.move(t, c("camera"), sw, "ge9")
		r.sweep(t)
		r.sweep(t)
		got["moved off a dark port"+with] = r.roots(t, from)
		r.move(t, c("camera"), sw, "ge2")
		r.sweep(t)
		r.sweep(t)
		got["moved back onto a dark port"+with] = r.roots(t, from)
		r.link(t, sw, "ge2", "up")
		r.reach(t, "up", c("camera"))
	}

	// It moves to another port of a switch that is out: the switch still
	// explains it.
	from = r.now(t)
	r.reach(t, "down", sw, c("camera"))
	r.sweep(t)
	r.move(t, c("camera"), sw, "ge9")
	r.sweep(t)
	r.sweep(t)
	got["moved to another port of a dark switch"] = r.roots(t, from)
	r.reach(t, "up", sw, c("camera"))

	darkPorts := map[string]string{
		c("codec") + " reachability-lost":     pdu + " reachability-lost",
		c("video-bar") + " reachability-lost": pdu + " reachability-lost",
		sw + " port-link-down":                pdu + " reachability-lost",
		pdu + " reachability-lost":            "",
	}
	want := map[string]map[string]string{
		"the ports of a dark pdu's loads, noticed first": darkPorts,
		"the ports of a dark pdu's loads, noticed last":  darkPorts,
		"a host link": {
			c("people-counter") + " reachability-lost": c("touch-control") + " reachability-lost",
			c("touch-control") + " reachability-lost":  "",
		},
		"a host link removed while its alarm is open": {
			c("people-counter") + " reachability-lost": "",
			c("touch-control") + " reachability-lost":  "",
		},
		"a power link": {
			c("main-display") + " reachability-lost": pdu + " reachability-lost",
			pdu + " reachability-lost":               "",
		},
		"a power link removed while its alarm is open": {
			c("main-display") + " reachability-lost": "",
			pdu + " reachability-lost":               "",
		},
		"a path link": {
			c("scheduling-panel") + " reachability-lost": sw + " reachability-lost",
			sw + " reachability-lost":                    "",
		},
		"a path link removed while its alarm is open": {
			c("scheduling-panel") + " reachability-lost": "",
			sw + " reachability-lost":                    "",
		},
		"a signal link": {
			second + " no-signal":           c("dsp") + " reachability-lost",
			c("dsp") + " reachability-lost": "",
		},
		"a signal link removed while its alarm is open": {
			second + " no-signal":           "",
			c("dsp") + " reachability-lost": "",
		},
		// The port's alarm closed as the camera left, and a closed alarm keeps
		// its place as the cause.
		"moved off a dark port": {
			c("camera") + " reachability-lost": sw + " port-link-down",
			sw + " port-link-down":             "",
		},
		"moved back onto a dark port": {
			c("camera") + " reachability-lost": sw + " port-link-down",
			sw + " port-link-down":             "",
		},
		"moved off a dark port, another left on it": {
			c("camera") + " reachability-lost": "",
			sw + " port-link-down":             "",
		},
		// People were told about it while it stood alone, so it stays so.
		"moved back onto a dark port, another left on it": {
			c("camera") + " reachability-lost": "",
			sw + " port-link-down":             "",
		},
		"moved to another port of a dark switch": {
			c("camera") + " reachability-lost": sw + " reachability-lost",
			sw + " reachability-lost":          "",
		},
		"no signal from a source that is out": {
			c("codec") + " reachability-lost":          "",
			c("dsp") + " reachability-lost":            "",
			c("control-system") + " reachability-lost": "",
			c("main-display") + " no-signal":           c("codec") + " reachability-lost",
			second + " no-signal":                      c("dsp") + " reachability-lost",
			huddle + " no-signal":                      "",
		},
		"a source takes in what it feeds": {
			c("codec") + " reachability-lost":          "",
			c("dsp") + " reachability-lost":            "",
			c("control-system") + " reachability-lost": "",
			c("main-display") + " no-signal":           c("codec") + " reachability-lost",
			second + " no-signal":                      c("dsp") + " reachability-lost",
			huddle + " no-signal":                      "",
		},
		"no signal below a dark pdu": {
			c("codec") + " reachability-lost":          pdu + " reachability-lost",
			c("dsp") + " reachability-lost":            pdu + " reachability-lost",
			c("control-system") + " reachability-lost": pdu + " reachability-lost",
			c("main-display") + " no-signal":           pdu + " reachability-lost",
			second + " no-signal":                      pdu + " reachability-lost",
			huddle + " no-signal":                      "",
			pdu + " reachability-lost":                 "",
		},
		"no signal from a source that answers": {
			c("main-display") + " no-signal": "",
			second + " no-signal":            "",
			huddle + " no-signal":            "",
		},
		"a port takes in what is plugged into it": {
			c("camera") + " reachability-lost":           sw + " port-link-down",
			c("scheduling-panel") + " reachability-lost": "",
			sw + " port-link-down":                       "",
		},
		"a held outlet and the port behind it": {},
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
			c("people-counter") + " reachability-lost":   sw + " reachability-lost",
			c("scheduling-panel") + " reachability-lost": sw + " reachability-lost",
			c("touch-control") + " reachability-lost":    sw + " reachability-lost",
			sw + " reachability-lost":                    "",
		},
		"a dark port": {
			c("people-counter") + " reachability-lost": "",
			c("touch-control") + " reachability-lost":  sw + " port-link-down",
			sw + " port-link-down":                     "",
		},
		"a chain in one round": {
			c("amplifier") + " reachability-lost":      pdu + " reachability-lost",
			c("camera") + " reachability-lost":         pdu + " reachability-lost",
			c("people-counter") + " reachability-lost": pdu + " reachability-lost",
			pdu + " reachability-lost":                 "",
			sw + " reachability-lost":                  pdu + " reachability-lost",
		},
		"routing explains no picture": {
			train + " no-picture-front-display": train + " routing-front-display",
			train + " routing-front-display":    "",
		},
		"a held outlet": {},
	}
	t.Logf("%d alarms raised across the phases", r.raised(t))
	if ran, recorded := slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)); !slices.Equal(ran, recorded) {
		t.Errorf("phases run %q, want those recorded %q", ran, recorded)
	}
	for phase := range got {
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
	actor     string              // the person who issues commands, once one has
	held      map[string][]string // the components each outlet command held, by outlet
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
	// What these tests compare was read before a service could fill a slot
	// (#3756), so the lab here asks for none: its platform reports nothing, and
	// every meeting room would read short of it.
	if _, err := conn.Exec(ctx, `delete from system_slot where name = 'meeting-service'`); err != nil {
		t.Fatal(err)
	}
	r := &rootRig{ctx: ctx, gw: gw, conn: conn, all: scope.Set{All: true}, ids: map[string]string{}, endpoints: map[string][]string{}, held: map[string][]string{}}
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

func (r *rootRig) depend(t *testing.T, comp string, spec storagetest.Link) {
	t.Helper()
	if _, err := storagetest.Connect(r.ctx, r.gw, "", comp, spec, r.all); err != nil {
		t.Fatalf("%s depends on %s: %v", comp, spec.Upstream, err)
	}
}

// remove ends a link, and returns what would put it back.
func (r *rootRig) remove(t *testing.T, comp, kind, upstream string) storagetest.Link {
	t.Helper()
	put := storagetest.Link{Upstream: upstream, Kind: kind}
	if kind != storage.DependencyHost {
		put.Port = r.connection(t, comp, upstream, kind).UpstreamInstance
	}
	if err := storagetest.Disconnect(r.ctx, r.gw, "", comp, kind, upstream, r.all); err != nil {
		t.Fatalf("remove the %s link of %s to %s: %v", kind, comp, upstream, err)
	}
	return put
}

// connection is the live connection of the kind from upstream to comp, or of
// any kind that names a port when kind is "".
func (r *rootRig) connection(t *testing.T, comp, upstream, kind string) storage.Relationship {
	t.Helper()
	l, err := r.gw.ListComponentRelationships(r.ctx, r.ids[comp], relationship.TypeConnection, storagetest.LinkScopes(r.all))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range l.Relationships {
		if d.UpstreamName == upstream && (d.Kind == kind || kind == "" && d.UpstreamInstance != "") {
			return d
		}
	}
	t.Fatalf("%s has no %s connection from %s: %+v", comp, kind, upstream, l.Relationships)
	return storage.Relationship{}
}

// move accepts a proposal that puts comp on another port of its switch.
func (r *rootRig) move(t *testing.T, comp, sw, port string) {
	t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, `insert into dependency_proposal (component_id, upstream_id, kind, outlet, port, source, evidence, proposed_at, observed_at)
		values ($1, $2, 'path', '', $3, 'switch-tables', '[]', now(), now())
		on conflict on constraint dependency_proposal_edge_key do update set state = 'open', decided_at = null, decided_by = null
		returning id::text`, r.ids[comp], r.ids[sw], port).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.gw.AcceptDependencyProposal(r.ctx, "", id, storagetest.LinkScopes(r.all)); err != nil {
		t.Fatalf("move %s to %s: %v", comp, port, err)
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
	r.clock = later(r.clock)
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[sw],
		Key: storage.PortLinkKey, Instance: port, Value: value, TS: r.clock}}); err != nil {
		t.Fatalf("link %s %s %s: %v", sw, port, value, err)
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

// noSignalRule raises an alarm on each of comps while it reads no signal.
func (r *rootRig) noSignalRule(t *testing.T, comps ...string) {
	t.Helper()
	crit := func(v string) rules.Criteria {
		b, _ := json.Marshal(v)
		return rules.Criteria{Op: "eq", Value: b}
	}
	clear := crit("present")
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "no-signal", SampleKey: "signal-state",
		Fire: crit("absent"), Clear: &clear, Severity: "high"}, r.all); err != nil {
		t.Fatal(err)
	}
	for _, comp := range comps {
		if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", "no-signal", storage.EventRuleBindingSpec{Component: r.ids[comp], VariableRead: r.all}, r.all, r.all); err != nil {
			t.Fatalf("bind no-signal to %s: %v", comp, err)
		}
	}
}

// signal has each component read its signal as value, in one push.
func (r *rootRig) signal(t *testing.T, value string, comps ...string) {
	t.Helper()
	r.clock = later(r.clock)
	var evs []storage.PropertySampleWrite
	for _, comp := range comps {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.ids[comp], Key: "signal-state", Value: value, TS: r.clock})
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), evs); err != nil {
		t.Fatalf("signal %s on %v: %v", value, comps, err)
	}
}

// linkOf is the outlet or the port of upstream that comp hangs off.
func (r *rootRig) linkOf(t *testing.T, comp, upstream string) string {
	t.Helper()
	return r.connection(t, comp, upstream, "").UpstreamInstance
}

// gatedBy is the components with an endpoint an outpost stops polling while
// upstream does not answer, as the outposts' worklists say it.
func (r *rootRig) gatedBy(t *testing.T, upstream string) []string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select name from outpost order by name`)
	if err != nil {
		t.Fatal(err)
	}
	outposts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, o := range outposts {
		wl, err := r.gw.OutpostWorklist(r.ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range wl.Tasks {
			for _, up := range task.PathUpstreams {
				if up.ComponentName == upstream {
					found[r.componentOf(t, task.EndpointID)] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

func (r *rootRig) componentOf(t *testing.T, endpoint string) string {
	t.Helper()
	var name string
	if err := r.conn.QueryRow(r.ctx, `select c.name from endpoint e join component c on c.id = e.component where e.id = $1::uuid`, endpoint).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// issuer is the person the test issues commands as.
func (r *rootRig) issuer(t *testing.T) string {
	t.Helper()
	if r.actor != "" {
		return r.actor
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BootstrapOwner(r.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	if err := r.conn.QueryRow(r.ctx, `select user_id::text from person where username = 'root'`).Scan(&r.actor); err != nil {
		t.Fatal(err)
	}
	return r.actor
}

// holdOutlet switches a PDU's outlet off through its switching API, delivers
// the command to the PDU's outpost, and lands what that outpost publishes for
// each endpoint of the component the outlet feeds: its gate closed with the
// command's disrupted reason.
func (r *rootRig) holdOutlet(t *testing.T, pdu, outlet, fed string) {
	t.Helper()
	cmd, err := r.gw.IssueCommand(r.ctx, r.issuer(t), "component", pdu, "set-outlet", "", nil, json.RawMessage(fmt.Sprintf(`{"outlet": %s, "state": "off"}`, outlet)))
	if err != nil {
		t.Fatalf("switch %s outlet %s off: %v", pdu, outlet, err)
	}
	var outpost string
	if err := r.conn.QueryRow(r.ctx, `select o.name from endpoint e join outpost o on o.user_id = e.outpost_id
		where e.component = $1::uuid limit 1`, r.ids[pdu]).Scan(&outpost); err != nil {
		t.Fatal(err)
	}
	sent, err := r.gw.PendingOutpostCommands(r.ctx, outpost)
	if err != nil {
		t.Fatal(err)
	}
	holds := map[string]bool{}
	for _, d := range sent {
		if d.ID != cmd.ID {
			continue
		}
		for _, ep := range d.HoldEndpoints {
			holds[r.componentOf(t, ep)] = true
		}
	}
	r.held[outlet] = slices.Sorted(maps.Keys(holds))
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
