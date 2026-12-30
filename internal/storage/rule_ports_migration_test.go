package storage_test

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

const rulePortsVersion = "20261229202911"

// A saved rule written with the old name for the ports others are plugged into
// (#4165) reads the same ports under the new name: what was open stays open, a
// streak that had started carries on, and the same ports raise and clear.
func TestARuleSavedWithTheOldPortListRaisesTheSameAlarms(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	conn := connectDSN(t, f.dsn)
	for comp, port := range map[string]string{"speaker-1": "ge2", "display-1": "ge3", "display-2": "ge4", "decoder-1": "ge5"} {
		if err := storagetest.Disconnect(f.ctx, f.gw, "", comp, connection.KindNetworkLink, "switch-1", f.all); err != nil && comp != "speaker-1" {
			t.Fatal(err)
		}
		if _, err := storagetest.Connect(f.ctx, f.gw, "", comp, storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: port}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "my-ports", SampleKey: storage.PortLinkKey,
		Fire: rules.Criteria{Expr: `value == "down" && instance in component.connection_ports.network.source`}, Clear: ptrCriteria(rules.Criteria{Expr: `value == "up"`}),
		Severity: "high"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "my-ports")
	link := func(port, v string) {
		t.Helper()
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
			Key: storage.PortLinkKey, Instance: port, Value: v, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	elapse := func() {
		t.Helper()
		mustExec(t, conn, `update component_event_rule_state set since = since - interval '20 seconds'`)
		if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	open := func() []string {
		t.Helper()
		as, err := f.gw.ListAlarms(f.ctx, "switch-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range as {
			if a.RaisedByRule != nil {
				out = append(out, *a.RaisedByRule+" "+a.Instance())
			}
		}
		slices.Sort(out)
		return out
	}
	// ge2 is dark and has alarms open; ge3 has just gone dark, so the shipped
	// rule's wait has begun; ge9 is dark with nothing plugged in.
	link("ge2", "down")
	elapse()
	link("ge3", "down")
	link("ge9", "down")
	before := open()
	same(t, "open before", before, "my-ports ge2", "my-ports ge3", "port-link-down ge2")
	const saved = `select concat_ws(' | ', name, version, updated_at, fire_criteria->>'expr', clear_criteria->>'expr') from component_event_rule
		where fire_criteria::text like '%\_ports%' order by name`
	const waiting = `select to_jsonb(s)::text from component_event_rule_state s order by 1`
	rules, streaks := textRows(t, conn, saved), textRows(t, conn, waiting)

	if err := migrate.RollbackBelow(f.dsn, rulePortsVersion); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if n := scalar(t, conn, `select count(*)::text from component_event_rule where fire_criteria->>'expr' like '%component.dependent\_ports%'`); n != "2" {
		t.Fatalf("%s rules say dependent_ports once down, want both", n)
	}
	// A person may have written it any way the language takes.
	forms := map[string]string{
		`instance in component.dependent_ports`:                                    `instance in component.connection_ports.network.source`,
		`instance in component?.dependent_ports`:                                   `instance in component.connection_ports.network.source`,
		`instance in component . dependent_ports && value != "x"`:                  `instance in component.connection_ports.network.source && value != "x"`,
		`instance in component["dependent_ports"]`:                                 `instance in component.connection_ports.network.source`,
		"instance in component[`dependent_ports`]":                                 `instance in component.connection_ports.network.source`,
		`len(component.dependent_ports) > 0 || "ge1" in component.dependent_ports`: `len(component.connection_ports.network.source) > 0 || "ge1" in component.connection_ports.network.source`,
		`value == "dependent_ports"`:                                               `value == "dependent_ports"`,
	}
	binding := scalar(t, conn, `select b.id::text from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id where r.name = 'my-ports' limit 1`)
	for old, want := range forms {
		mustExec(t, conn, `update component_event_rule_binding set fire_criteria = jsonb_build_object('expr', $1::text) where id = $2::uuid`, old, binding)
		if err := migrate.Run(f.dsn); err != nil {
			t.Fatalf("migrate up: %v", err)
		}
		if got := scalar(t, conn, `select fire_criteria->>'expr' from component_event_rule_binding where id = '`+binding+`'`); got != want {
			t.Errorf("%s became %s, want %s", old, got, want)
		}
		mustExec(t, conn, `update component_event_rule_binding set fire_criteria = null where id = $1::uuid`, binding)
		if err := migrate.RollbackBelow(f.dsn, rulePortsVersion); err != nil {
			t.Fatalf("migrate down: %v", err)
		}
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	same(t, "the rules, their versions and dates", textRows(t, conn, saved), rules...)
	same(t, "the waits that had begun", textRows(t, conn, waiting), streaks...)
	same(t, "open after", open(), before...)

	elapse()
	same(t, "once ge3's wait is over", open(), "my-ports ge2", "my-ports ge3", "port-link-down ge2", "port-link-down ge3")
	link("ge4", "down")
	link("ge2", "up")
	elapse()
	same(t, "after ge4 goes dark and ge2 is back", open(), "my-ports ge3", "my-ports ge4", "port-link-down ge3", "port-link-down ge4")
}
