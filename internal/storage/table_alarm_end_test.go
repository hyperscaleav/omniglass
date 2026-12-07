package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// When a table instance ends, its firings end and the alarm on it clears
// with the end's reason (#2888, ADR-2877 point 5): expired, ended by an
// operator, its table gone, or its endpoint deleted.

func TestAnAlarmClearsWithItsReasonWhenItsInstanceExpires(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	now := time.Now()

	// Inside its expiry: held.
	r.ends(t, now.Add(6*24*time.Hour))
	if a := r.alarm(t, "f2"); !a.Active() {
		t.Fatalf("f2 missing inside its expiry: want its alarm held, got %+v", a)
	}

	// Past it (the clock pinned eight days on): the instance ends, and so do
	// its firing and alarm, with the reason.
	if n := r.ends(t, now.Add(8*24*time.Hour)); n.Expired != 1 || n.Released != 1 {
		t.Fatalf("eight days on: want f2 ended and its rule released, got %+v", n)
	}
	a := r.alarm(t, "f2")
	if a.Active() || r.firing(t, "f2") || a.InstanceMissingSince != nil {
		t.Fatalf("f2 expired: want its alarm cleared and its firing ended, got %+v firing %v", a, r.firing(t, "f2"))
	}
	if reason, actor := r.clearAudit(t, a.ID); reason != "expired" || actor != nil {
		t.Fatalf("the clear: want reason expired, by the platform, got %q by %v", reason, actor)
	}
	if lines := r.timeline(t, a); !hasLine(lines, "rule-cleared: ", "instance f2 expired") {
		t.Fatalf("the cleared alarm's timeline: want the clear naming the expiry, got %q", lines)
	}
	if n := r.count(t, `select count(*) from event e join event_type ty on ty.id = e.event_type_id
		where ty.name = 'rule-cleared' and e.alarm_id = '`+a.ID+`' and e.component_id = $1::uuid`); n != 1 {
		t.Fatalf("the end: %d rule-cleared events carrying the alarm, want one", n)
	}
	// The next sweep finds nothing more to release.
	if n := r.ends(t, now.Add(9*24*time.Hour)); n.Released != 0 {
		t.Fatalf("a second sweep: want nothing more released, got %+v", n)
	}
}

func TestAnAlarmClearsWhenAnOperatorEndsItsInstance(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	all := scope.Set{All: true}
	if _, err := r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all); err != nil {
		t.Fatalf("end f2: %v", err)
	}
	a := r.alarm(t, "f2")
	if a.Active() || r.firing(t, "f2") {
		t.Fatalf("f2 ended by an operator: want its alarm cleared and firing ended, got %+v", a)
	}
	if reason, _ := r.clearAudit(t, a.ID); reason != "operator" {
		t.Fatalf("the clear: want reason operator, got %q", reason)
	}
	if lines := r.timeline(t, a); !hasLine(lines, "rule-cleared: ", "instance f2 ended by an operator") {
		t.Fatalf("the cleared alarm's timeline: %q", lines)
	}
}

func TestAnAlarmClearsWhenItsTableIsGone(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	plain := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: plain}); err != nil {
		t.Fatalf("read no table: %v", err)
	}
	if n := r.ends(t, time.Now()); n.TableGone != 2 || n.Released != 1 {
		t.Fatalf("a poll that reads no table: want both rows ended and f2's rule released, got %+v", n)
	}
	a := r.alarm(t, "f2")
	if a.Active() {
		t.Fatalf("f2's table gone: want its alarm cleared, got %+v", a)
	}
	if reason, _ := r.clearAudit(t, a.ID); reason != "table_gone" {
		t.Fatalf("the clear: want reason table_gone, got %q", reason)
	}
}

func TestDeletingAnEndpointClearsTheAlarmsOnItsSeries(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1400, "f2": 1500}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1410}, "f1") // f2 held, f1 live
	all := scope.Set{All: true}
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
		t.Fatalf("delete the endpoint: %v", err)
	}
	for _, in := range []string{"f1", "f2"} {
		a := r.alarm(t, in)
		if a.Active() || r.firing(t, in) {
			t.Fatalf("%s, its endpoint deleted: want its alarm cleared and firing ended, got %+v", in, a)
		}
		if reason, _ := r.clearAudit(t, a.ID); reason != "endpoint_gone" {
			t.Fatalf("%s's clear: want reason endpoint_gone, got %q", in, reason)
		}
		if lines := r.timeline(t, a); !hasLine(lines, "rule-cleared: ", "endpoint http deleted") {
			t.Fatalf("%s's timeline: want the clear naming the deleted endpoint, got %q", in, lines)
		}
	}
	var verdict string
	if err := r.conn.QueryRow(r.ctx, `select value #>> '{}' from property p join property_type t on t.id = p.property_type_id
		where p.component_id = $1::uuid and t.name = 'health' order by p.ts desc, p.id desc limit 1`, r.comp).Scan(&verdict); err != nil {
		t.Fatalf("health: %v", err)
	}
	if verdict != "healthy" {
		t.Fatalf("every alarm cleared: want the component healthy, got %q", verdict)
	}
}

// The gap ADR-2877 names: nothing ended a firing whose observer went away,
// so an alarm on a plain value (the component's own, at the empty instance)
// stayed open after its endpoint was deleted.
func TestDeletingAnEndpointClearsTheAlarmOnAPlainValueItObserved(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	g := storage.IngestGroup{Writer: w, Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: "fan-speed", Source: "http", Value: 1500, TS: r.base}}}
	if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "plain-1", Groups: []storage.IngestGroup{g}}); err != nil || !res.Landed {
		t.Fatalf("land a plain fan-speed: %+v %v", res, err)
	}
	if a := r.alarm(t, ""); !a.Active() {
		t.Fatalf("a plain fan-speed over 1300: want its alarm open, got %+v", a)
	}
	all := scope.Set{All: true}
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
		t.Fatalf("delete the endpoint: %v", err)
	}
	a := r.alarm(t, "")
	if a.Active() || r.firing(t, "") {
		t.Fatalf("its only observer deleted: want the alarm cleared and the firing ended, got %+v", a)
	}
	if reason, _ := r.clearAudit(t, a.ID); reason != "endpoint_gone" {
		t.Fatalf("the clear: want reason endpoint_gone, got %q", reason)
	}
}

// A driver update that renames the table's poll ends its rows as table_gone
// (the review of #2910's rulings of 2026-11-30): the alarm held on a row
// releases though no poll of the current spec emits the key under the old
// table's name.
func TestAnAlarmClearsWhenItsTablesPollIsRenamed(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	renamed := []byte(strings.Replace(string(tableSpec("fans")), `"name": "fans"`, `"name": "fans2"`, 1))
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: renamed}); err != nil {
		t.Fatalf("rename the table's poll: %v", err)
	}
	if n := r.ends(t, time.Now()); n.TableGone != 2 || n.Released != 1 {
		t.Fatalf("the fans poll renamed: want both rows ended and f2's rule released, got %+v", n)
	}
	if a := r.alarm(t, "f2"); a.Active() {
		t.Fatalf("f2's table renamed away: want its alarm cleared, got %+v", a)
	}
}

// A rule with no clear event type writes no clear event and, since the
// evaluator's clear writes no audit row (#3357), the alarm row itself keeps
// why it cleared, and the timeline reads it there.
func TestARuleWithNoClearEventKeepsItsClearReasonOnTheAlarm(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hotClearing(t, "")
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	now := time.Now()
	if n := r.ends(t, now.Add(8*24*time.Hour)); n.Expired != 1 {
		t.Fatalf("eight days on: want f2 expired, got %+v", n)
	}
	a := r.alarm(t, "f2")
	if a.Active() {
		t.Fatalf("f2 expired: want its alarm cleared, got %+v", a)
	}
	var reason string
	var audits, events int
	if err := r.conn.QueryRow(r.ctx, `select coalesce(cleared_reason, ''),
			(select count(*) from audit_log where resource = 'alarm' and resource_id = $1 and verb in ('create', 'update')),
			(select count(*) from event where alarm_id = $1::uuid and event_type_id = (select id from event_type where name = 'rule-cleared'))
		from alarm where id = $1::uuid`, a.ID).Scan(&reason, &audits, &events); err != nil {
		t.Fatal(err)
	}
	if reason != "expired" || audits != 0 || events != 0 {
		t.Fatalf("cleared_reason %q, %d audit rows, %d clear events; want expired, none, none", reason, audits, events)
	}
	if lines := r.timeline(t, a); !hasLine(lines, "clear: ", "expired") {
		t.Fatalf("the cleared alarm's timeline: want a clear line naming the reason, got %q", lines)
	}
}
