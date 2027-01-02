package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// busyRig is a switch with a rule that trips on a port only while something is
// connected to it, and the port already saying 90.
type busyRig struct {
	*connRig
	sc storage.RelationshipScopes
}

func newBusyRig(t *testing.T, fire string, bind func(*busyRig)) *busyRig {
	t.Helper()
	r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
	r.sc = storagetest.LinkScopes(r.all)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: "participant-count",
		Fire: exprCriteria(fire), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bind(r)
	r.report(t, 90)
	return r
}

func bindSwitch(t *testing.T) func(*busyRig) {
	return func(r *busyRig) { bindComponents(t, r.gw, "busy-port", "sw") }
}

const busyConnected = `value > 50 && instance in component.connection_ports.network.source`

func (r *busyRig) report(t *testing.T, v float64) {
	t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["sw"],
		Key: "participant-count", Instance: "ge1", Value: v, Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
}

func (r *busyRig) tick(t *testing.T) {
	t.Helper()
	if err := r.gw.EventTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

func (r *busyRig) connect(t *testing.T) string {
	t.Helper()
	made, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "sw", "ge1", "tv"), r.sc)
	if err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	return made.ID
}

func (r *busyRig) open(t *testing.T, when string, want int) {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm a join component_event_rule e on e.id = a.raised_by_rule_id
		where e.name = 'busy-port' and a.cleared_at is null`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Errorf("%s: %d open, want %d", when, n, want)
	}
}

// The table of what makes a rule run again for a port (#4411): the port says
// the same thing throughout, and only what is connected to it changes. The
// event tick is what evaluates, so each is done within a second of the write.
func TestAPortRuleRunsAgainWhenItsConnectionsChange(t *testing.T) {
	t.Parallel()

	t.Run("connected", func(t *testing.T) {
		t.Parallel()
		r := newBusyRig(t, busyConnected, bindSwitch(t))
		r.open(t, "nothing connected", 0)
		r.connect(t)
		r.open(t, "connected", 1)
	})

	t.Run("ended", func(t *testing.T) {
		t.Parallel()
		r := newBusyRig(t, busyConnected, bindSwitch(t))
		id := r.connect(t)
		r.report(t, 91)
		r.open(t, "connected", 1)
		if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		r.open(t, "ended", 0)
	})

	t.Run("the far end is deleted", func(t *testing.T) {
		t.Parallel()
		r := newBusyRig(t, busyConnected, bindSwitch(t))
		r.connect(t)
		r.report(t, 91)
		r.open(t, "connected", 1)
		if err := r.gw.DeleteComponent(r.ctx, "", "tv", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		r.open(t, "deleted", 0)
	})

	t.Run("still trips without it", func(t *testing.T) {
		t.Parallel()
		r := newBusyRig(t, `value > 50 && (instance == "ge1" || instance in component.connection_ports.network.source)`, bindSwitch(t))
		id := r.connect(t)
		if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		r.open(t, "ended", 1)
	})

	t.Run("an override of one component reads the ports", func(t *testing.T) {
		t.Parallel()
		r := newBusyRig(t, `value > 500`, func(r *busyRig) {
			fire := exprCriteria(busyConnected)
			if err := storage.ExportBindRule(r.ctx, r.gw, "busy-port", storage.EventRuleBindingSpec{Component: "sw",
				Overrides: storage.EventRuleOverrides{Fire: &fire}}); err != nil {
				t.Fatal(err)
			}
		})
		r.connect(t)
		r.open(t, "connected", 1)
	})
}

// The wake that follows a connection can be lost: the server stops, or the
// message to the server holding the component does not arrive. The mark it
// left in the database still has the rule run.
func TestAPortRuleRunsAgainWhenTheWakeOfItsConnectionIsLost(t *testing.T) {
	t.Parallel()
	r := newBusyRig(t, busyConnected, bindSwitch(t))
	r.gw.SetWaker(&dropWaker{})
	r.connect(t)
	time.Sleep(1500 * time.Millisecond)
	r.tick(t)
	r.open(t, "connected, wake lost", 1)
}

// A connection runs only the series of its own port, unless a rule reads the
// list another way.
func TestAConnectionRunsOnlyWhatReadsItsPort(t *testing.T) {
	t.Parallel()
	const due = `select instance from component_event_due order by 1`
	for name, tc := range map[string]struct {
		fire string
		want []string
	}{
		"its own port is asked": {busyConnected, []string{"ge1"}},
		"the list is read":      {`value > 50 && len(component.connection_ports.network.source) > 0`, []string{"ge1", "ge2"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newBusyRig(t, tc.fire, bindSwitch(t))
			if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["sw"],
				Key: "participant-count", Instance: "ge2", Value: 90, Source: "feed", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			// The wake is dropped, so what the connection marked is still there.
			r.gw.SetWaker(&dropWaker{})
			if _, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "sw", "ge1", "tv"), r.sc); err != nil {
				t.Fatal(err)
			}
			same(t, "marked due", textRows(t, r.conn, due), tc.want...)
		})
	}
}

// Many connections decided in one go each run the rules, and one that is
// refused does not stop the others.
func TestAPortRuleRunsAgainForEachOfManyConnections(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateEventRule(t.Context(), "", storage.EventRuleSpec{Name: "busy-port", SampleKey: "participant-count",
		Fire: exprCriteria(busyConnected), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "busy-port", "sw-r")
	if _, err := storagetest.Connect(t.Context(), r.gw, r.actor, "sw-r", storagetest.Link{Upstream: "cam-r", Kind: connection.KindNetworkLink, Port: "1"}, all); err != nil {
		t.Fatal(err)
	}
	for _, port := range []string{"ge1", "ge2", "ge3"} {
		if err := r.gw.InsertMetricSamples(t.Context(), storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["sw-r"],
			Key: "participant-count", Instance: port, Value: 90, Source: "feed", TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.gw.EventTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	// cam-r already feeds the switch, so the switch feeding it is a loop.
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r", "3": "tp-r"})
	r.discover(t)
	res := r.decide(t, true, allApprovalScopes(), r.itemOf(t, "bar-r"), r.itemOf(t, "cam-r"), r.itemOf(t, "tp-r"))
	if res[0].Err != nil || !errors.Is(res[1].Err, storage.ErrConnectionLoop) || res[2].Err != nil {
		t.Fatalf("approved = %v, %v, %v; want only the loop refused", res[0].Err, res[1].Err, res[2].Err)
	}
	if err := r.gw.EventTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "the ports with an alarm open", textRows(t, connectDSN(t, r.dsn), `select right(a.dedup_key, 3) from alarm a
		join component_event_rule e on e.id = a.raised_by_rule_id where e.name = 'busy-port' and a.cleared_at is null order by 1`), "ge1", "ge3")
}

// A rule with its own clear condition (#4411, #4369): taking a cable away
// closes the alarm when the rule no longer trips, even between the fire and
// clear limits. Its clear condition keeps its normal job everywhere else.
func TestARemovedCableClosesAnAlarmWhoseRuleNoLongerTrips(t *testing.T) {
	t.Parallel()
	const onCable = `value > 50 && instance in component.connection_ports.network.source`
	const onTwo = `value > 50 && len(component.connection_ports.network.source) > 1`
	rig := func(t *testing.T, fire string) *busyRig {
		t.Helper()
		r := &busyRig{connRig: newConnRig(t, "sw", "tv", "cam")}
		r.sc = storagetest.LinkScopes(r.all)
		clear := exprCriteria(`value < 10`)
		if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: "participant-count",
			Fire: exprCriteria(fire), Clear: &clear, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
			t.Fatal(err)
		}
		bindComponents(t, r.gw, "busy-port", "sw")
		return r
	}
	link := func(t *testing.T, r *busyRig, port, down string) string {
		t.Helper()
		made, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "sw", port, down), r.sc)
		if err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		return made.ID
	}
	unlink := func(t *testing.T, r *busyRig, id string) {
		t.Helper()
		if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
	}
	openPorts := func(t *testing.T, r *busyRig, when, want string) {
		t.Helper()
		got := scalar(t, r.conn, `select coalesce(string_agg(split_part(a.dedup_key, ':', 3), ' ' order by a.dedup_key), '') from alarm a
			join component_event_rule e on e.id = a.raised_by_rule_id where e.name = 'busy-port' and a.cleared_at is null`)
		if got != want {
			t.Errorf("%s: open on %q, want %q", when, got, want)
		}
	}
	reason := func(t *testing.T, r *busyRig) {
		t.Helper()
		if got := scalar(t, r.conn, `select coalesce(cleared_reason, '') from alarm where cleared_at is not null order by cleared_at desc limit 1`); got != storage.ClearReasonLinkEnded {
			t.Errorf("closed with reason %q, want %q", got, storage.ClearReasonLinkEnded)
		}
	}

	t.Run("above the fire limit when the cable goes", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onCable)
		r.report(t, 90)
		id := link(t, r, "ge1", "tv")
		openPorts(t, r, "connected", "ge1")
		unlink(t, r, id)
		openPorts(t, r, "ended", "")
		reason(t, r)
	})
	t.Run("between the limits when its own cable goes", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onCable)
		r.report(t, 90)
		id := link(t, r, "ge1", "tv")
		r.report(t, 30)
		openPorts(t, r, "between the limits", "ge1")
		unlink(t, r, id)
		openPorts(t, r, "ended", "")
	})
	t.Run("between the limits when another port's cable goes", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onCable)
		r.report(t, 90)
		link(t, r, "ge1", "tv")
		r.report(t, 30)
		other := link(t, r, "ge2", "cam")
		openPorts(t, r, "another cable connected", "ge1")
		unlink(t, r, other)
		openPorts(t, r, "another cable ended", "ge1")
	})
	t.Run("a rule that reads the whole list", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onTwo)
		link(t, r, "ge1", "tv")
		other := link(t, r, "ge2", "cam")
		r.report(t, 90)
		openPorts(t, r, "two cables", "ge1")
		unlink(t, r, other)
		openPorts(t, r, "one of two ended", "")
		reason(t, r)
	})
	t.Run("a rule that reads the whole list and did not trip before", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onTwo)
		link(t, r, "ge1", "tv")
		other := link(t, r, "ge2", "cam")
		r.report(t, 90)
		r.report(t, 30)
		unlink(t, r, other)
		openPorts(t, r, "one of two ended", "ge1")
	})
	t.Run("the far end is deleted", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onCable)
		r.report(t, 90)
		link(t, r, "ge1", "tv")
		r.report(t, 30)
		if err := r.gw.DeleteComponent(r.ctx, "", "tv", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		openPorts(t, r, "deleted", "")
	})
	t.Run("the wake is lost", func(t *testing.T) {
		t.Parallel()
		r := rig(t, onCable)
		r.report(t, 90)
		id := link(t, r, "ge1", "tv")
		r.report(t, 30)
		r.gw.SetWaker(&dropWaker{})
		unlink(t, r, id)
		time.Sleep(1500 * time.Millisecond)
		r.tick(t)
		openPorts(t, r, "ended, wake lost", "")
		reason(t, r)
	})
	// No rule left to read the key: the mark is spent, not left at the head of
	// the backstop's queue.
	for name, gone := range map[string]func(*busyRig) error{
		"turned off": func(r *busyRig) error {
			off := false
			_, err := r.gw.UpdateEventRule(r.ctx, "", "busy-port", storage.EventRulePatch{Enabled: &off}, all)
			return err
		},
		"deleted": func(r *busyRig) error { return r.gw.DeleteEventRule(r.ctx, "", "busy-port", all) },
		"moved to another key": func(r *busyRig) error {
			// A rule bound to the switch cannot move off a key it reports, so
			// the binding is lifted first.
			var binding string
			if err := r.conn.QueryRow(r.ctx, `select b.id::text from component_event_rule_binding b
				join component_event_rule e on e.id = b.rule_id where e.name = 'busy-port'`).Scan(&binding); err != nil {
				return err
			}
			if err := r.gw.DeleteEventRuleBinding(r.ctx, "", "busy-port", binding, all, all); err != nil {
				return err
			}
			key, fire, clear := storage.PortLinkKey, exprCriteria(`value == "down"`), exprCriteria(`value == "up"`)
			_, err := r.gw.UpdateEventRule(r.ctx, "", "busy-port", storage.EventRulePatch{SampleKey: &key, Fire: &fire, Clear: &clear}, all)
			return err
		},
	} {
		t.Run("the rule is "+name+" before the mark is read", func(t *testing.T) {
			t.Parallel()
			r := rig(t, onCable)
			id := link(t, r, "ge1", "tv")
			r.report(t, 90)
			r.gw.SetWaker(&dropWaker{})
			unlink(t, r, id)
			if err := gone(r); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1500 * time.Millisecond)
			r.tick(t)
			if got := scalar(t, r.conn, `select count(*)::text from component_event_due where lost_ports is not null`); got != "0" {
				t.Errorf("%s marks still name a lost port, want them spent", got)
			}
		})
	}
}

// A cable still runs the rule that reads a calculated value a person declared a
// value on top of (#4411), and the rule reads the declared one (#4549).
func TestAPortRuleReadsACalculatedValueUnderADeclaredOne(t *testing.T) {
	t.Parallel()
	r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
	r.sc = storagetest.LinkScopes(r.all)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: storage.PortLinkKey,
		Fire: exprCriteria(`value == "down" && len(component.connection_ports.network.source) > 0`), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "busy-port", "sw")
	for _, q := range []string{
		`insert into component_calc_rule (name, label, description, reduce, output_lane, output_property_type_id)
			select 'derived-link', 'Derived link', '', '{}', 'property', id from property_type where name = 'link-state'`,
		`insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, source_rule, source_rule_version)
			select now() - interval '1 minute', 'component', c.id, t.id, '', '"up"', 'calculated', 'calc', 'derived-link', 1 from component c, property_type t
			where c.name = 'sw' and t.name = 'link-state'`,
		`insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
			select now(), 'component', c.id, t.id, '', '"down"', 'declared', 'operator' from component c, property_type t
			where c.name = 'sw' and t.name = 'link-state'`,
	} {
		if _, err := r.conn.Exec(r.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	r.connect(t)
	r.open(t, "connected", 1)
}

// A mark that names a port that lost a link is spent only by a pass that
// evaluated the series and read that port. A pass that looked and did not
// leaves it (#4411).
func TestALostPortMarkIsKeptByAPassThatDidNotReadIt(t *testing.T) {
	t.Parallel()
	r := newBusyRig(t, busyConnected, bindSwitch(t))
	id := r.connect(t)
	r.gw.SetWaker(&dropWaker{})
	if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
		t.Fatal(err)
	}
	m := storage.ExportDueMark{}
	if err := r.conn.QueryRow(r.ctx, `select lane, component_id::text, key, instance, source, now() from component_event_due
		where lost_ports is not null`).Scan(&m.Lane, &m.Component, &m.Key, &m.Instance, &m.Source, &m.TS); err != nil {
		t.Fatal(err)
	}
	for _, pass := range []struct {
		read      []string
		evaluated bool
		left      string
	}{{nil, true, "1"}, {[]string{"ge2"}, true, "1"}, {[]string{"ge1"}, false, "1"}, {[]string{"ge1"}, true, "0"}} {
		tx, err := r.conn.Begin(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := storage.ExportSpendRead(r.ctx, tx, []storage.ExportDueMark{m}, pass.read, pass.evaluated); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(r.ctx); err != nil {
			t.Fatal(err)
		}
		if got := scalar(t, r.conn, `select count(*)::text from component_event_due where lost_ports is not null`); got != pass.left {
			t.Errorf("a pass that read %v left %s marks, want %s", pass.read, got, pass.left)
		}
	}
}

// A reading nothing reports any more, its endpoint deleted, is not evaluated
// again by a later write: what was closed with it stays closed (#4411).
func TestAReadingNothingReportsOpensNoAlarmWhenRulesRunAgain(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		key, fire string
		report    func(t *testing.T, r *busyRig)
	}{
		"metric": {"participant-count", `value > 50 && len(component.connection_ports.network.source) >= 0`, func(t *testing.T, r *busyRig) {
			if err := r.gw.InsertMetricSamples(r.ctx, storage.OutpostWriter(r.ids["sw"], "http"), []storage.MetricSampleWrite{{OwnerKind: "component",
				OwnerID: r.ids["sw"], Key: "participant-count", Instance: "ge1", Value: 90, Source: "http", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
		}},
		"property": {storage.PortLinkKey, `value == "down" && len(component.connection_ports.network.source) >= 0`, func(t *testing.T, r *busyRig) {
			if err := r.gw.InsertPropertySamples(r.ctx, storage.OutpostWriter(r.ids["sw"], "http"), []storage.PropertySampleWrite{{OwnerKind: "component",
				OwnerID: r.ids["sw"], Key: storage.PortLinkKey, Instance: "ge1", Value: "down", Source: "http", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
			r.sc = storagetest.LinkScopes(r.all)
			if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: c.key,
				Fire: exprCriteria(c.fire), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
				t.Fatal(err)
			}
			bindComponents(t, r.gw, "busy-port", "sw")
			if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge"}, r.all, r.all); err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, outpost_id, params)
				values ('http', 'http', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:80"}'::jsonb)`, r.ids["sw"]); err != nil {
				t.Fatal(err)
			}
			c.report(t, r)
			r.tick(t)
			r.open(t, "reported", 1)
			if err := r.gw.DeleteEndpoint(r.ctx, "", r.ids["sw"]+"/http", r.all, r.all); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			r.open(t, "endpoint deleted", 0)
			id := r.connect(t)
			r.open(t, "connected", 0)
			if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			r.open(t, "ended", 0)
			if err := storage.ExportWakeChangedValues(r.ctx, r.gw, r.ids["sw"]); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
			r.open(t, "values changed", 0)
		})
	}
}

// Deleting an outpost marks what was connected to its platform component, so it
// can cross a write that holds one of those marks and wants a row the delete
// holds. The delete runs again, as a component's does (#4411).
func TestAnOutpostDeleteThatDeadlocksOnAPortMarkRunsAgain(t *testing.T) {
	t.Parallel()
	r := &busyRig{connRig: newConnRig(t, "sw")}
	r.sc = storagetest.LinkScopes(r.all)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: "participant-count",
		Fire: exprCriteria(busyConnected), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "busy-port", "sw")
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge"}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	var far, id string
	if err := r.conn.QueryRow(r.ctx, `select c.name, c.id::text from outpost o join component c on c.id = o.platform_component_id
		where o.name = 'edge'`).Scan(&far, &id); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "sw", "ge1", far), r.sc); err != nil {
		t.Fatal(err)
	}
	r.gw.SetWaker(&dropWaker{})
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["sw"],
		Key: "participant-count", Instance: "ge1", Value: 90, Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}

	blocker, watch := connectDSN(t, r.dsn), connectDSN(t, r.dsn)
	tx, err := blocker.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	// The delete is the one Postgres ends: the blocker never looks for a deadlock.
	for _, q := range []string{`set local deadlock_timeout = '1h'`, `select 1 from component_event_due for update`} {
		if _, err := tx.Exec(r.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- r.gw.DeleteOutpost(r.ctx, "", "edge", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}, storage.SecretUse{})
	}()
	waitersReach(t, r.ctx, watch, 1)
	if _, err := tx.Exec(r.ctx, `select 1 from component where id = $1::uuid for update`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("delete the outpost: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the delete never finished")
	}
}

// The mark a cabling write leaves is its own: an unchanged reading that lands
// before the backstop reads it is passed over, and leaves it, so a lost wake
// still runs the port's rules (#4411).
func TestAnUnchangedReadingLeavesACablingMarkToBeEvaluated(t *testing.T) {
	t.Parallel()
	const down = `value == "down" && instance in component.connection_ports.network.source`
	rig := func(t *testing.T) (*busyRig, func()) {
		t.Helper()
		r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
		r.sc = storagetest.LinkScopes(r.all)
		if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: storage.PortLinkKey,
			Fire: exprCriteria(down), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
			t.Fatal(err)
		}
		bindComponents(t, r.gw, "busy-port", "sw")
		report := func() {
			t.Helper()
			if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
				OwnerID: r.ids["sw"], Key: storage.PortLinkKey, Instance: "ge1", Value: "down", Source: "feed", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			r.tick(t)
		}
		return r, report
	}
	t.Run("connected", func(t *testing.T) {
		t.Parallel()
		r, report := rig(t)
		report()
		report()
		r.gw.SetWaker(&dropWaker{})
		r.connect(t)
		r.gw.SetWaker(nil)
		report()
		time.Sleep(1500 * time.Millisecond)
		r.tick(t)
		r.open(t, "connected, wake lost, same reading again", 1)
	})
	t.Run("removed", func(t *testing.T) {
		t.Parallel()
		r, report := rig(t)
		report()
		id := r.connect(t)
		report()
		r.open(t, "connected", 1)
		r.gw.SetWaker(&dropWaker{})
		if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
			t.Fatal(err)
		}
		r.gw.SetWaker(nil)
		report()
		time.Sleep(1500 * time.Millisecond)
		r.tick(t)
		r.open(t, "removed, wake lost, same reading again", 0)
	})
	// The write's own wake spends its mark, so the backstop reads it no more.
	t.Run("woken", func(t *testing.T) {
		t.Parallel()
		r, report := rig(t)
		report()
		id := r.connect(t)
		left := func(when string) {
			t.Helper()
			if got := scalar(t, r.conn, `select count(*)::text from component_event_due`); got != "0" {
				t.Errorf("%s: %s marks left, want none", when, got)
			}
		}
		left("connected")
		if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
			t.Fatal(err)
		}
		r.tick(t)
		left("removed")
	})
}

// A pass spends a mark a cabling write left only if it locked it before it read
// the ports. Here the pass has no mark to lock, and the cable is written after it
// has read them and before its spend: the mark must stay (#4411). A trigger
// holds the pass there.
func TestAMarkWrittenAfterAPassReadThePortsStays(t *testing.T) {
	t.Parallel()
	r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
	r.sc = storagetest.LinkScopes(r.all)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: storage.PortLinkKey,
		Fire: exprCriteria(`value == "down" && instance in component.connection_ports.network.source`), Severity: "high",
		FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "busy-port", "sw")
	exec := func(sql string) {
		t.Helper()
		if _, err := r.conn.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// The test drives the passes, so no write runs one of its own.
	r.gw.EventKicks()
	wakes := &holdWaker{}
	r.gw.SetWaker(wakes)
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: r.ids["sw"], Key: storage.PortLinkKey, Instance: "ge1", Value: "down", Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.gw.ReceiveWakes(wakes.take())
	// Another pass spent the reading's own mark: this one has none to lock.
	exec(`delete from component_event_due`)
	exec(`create function hold_pass() returns trigger language plpgsql as
		$$ begin perform pg_advisory_xact_lock(4411); return null; end $$`)
	// The rule's stamp is written after the ports are read and before the spend.
	exec(`create trigger hold_pass before insert or update on component_event_rule_live for each statement execute function hold_pass()`)
	exec(`select pg_advisory_lock(4411)`)
	passed := make(chan struct{})
	go func() {
		defer close(passed)
		r.tick(t)
	}()
	for deadline := time.Now().Add(20 * time.Second); scalar(t, r.conn,
		`select count(*)::text from pg_locks where locktype = 'advisory' and objid = 4411 and not granted`) != "1"; {
		if time.Now().After(deadline) {
			t.Fatal("the pass never reached the hold")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Not r.connect, which runs a pass of its own.
	r.gw.SetWaker(&dropWaker{})
	if _, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "sw", "ge1", "tv"), r.sc); err != nil {
		t.Fatal(err)
	}
	r.gw.SetWaker(nil)
	exec(`select pg_advisory_unlock(4411)`)
	<-passed
	r.open(t, "the pass read no cable", 0)
	time.Sleep(1500 * time.Millisecond)
	r.tick(t)
	r.open(t, "the mark was still there", 1)
}
