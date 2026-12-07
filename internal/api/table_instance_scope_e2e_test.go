package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An operator removes a row from one table read (the architect's ruling of
// 2026-11-30 on #2910): DELETE .../instances/{instance}?endpoint=&poll= ends
// only that table's row and releases only the alarms held on the keys that
// table emits; with neither it ends the instance in every table, as before.
// Two tables of one endpoint, an outlet table (ports, outlet-state) and a
// sensor table (sensors, fan-speed), both hold a row named 3, missing in
// both, and a fan-speed rule holds an alarm on sensor 3.

// twoMissingThrees sets up that component and returns the fixture.
func twoMissingThrees(t *testing.T) *tableFixture {
	t.Helper()
	f := newTableFixtureSpec(t, twoTablesSpec)
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{Name: "fan-hot", SampleKey: "fan-speed",
		Fire: rules.Criteria{Op: "gt", Value: json.RawMessage(`1300`)}, Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		scope.Set{All: true}); err != nil {
		t.Fatalf("create the fan-hot rule: %v", err)
	}
	f.c.do(f.owner, http.MethodPost, "/event-rules/local/fan-hot/bindings", map[string]any{"component": f.comp}, http.StatusCreated)
	var sensors string
	if err := f.conn.QueryRow(f.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and t.spec->>'function' = 'sensors'`, f.compID).Scan(&sensors); err != nil {
		t.Fatalf("the sensors poll's task: %v", err)
	}
	land := func(task string, props map[string]string, metrics map[string]float64, order ...string) {
		t.Helper()
		f.seq++
		ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
		w := storage.OutpostWriter(f.compID, "http")
		w.Outpost = f.outpost
		g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
		for _, in := range order {
			if v, ok := props[in]; ok {
				g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "outlet-state", Instance: in, Source: "http", Value: v, TS: ts})
			}
			if v, ok := metrics[in]; ok {
				g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed", Instance: in, Source: "http", Value: v, TS: ts})
			}
		}
		res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("threes-%d", f.seq), Groups: []storage.IngestGroup{g}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land read %d: %+v %v", f.seq, res, err)
		}
	}
	land(f.task, map[string]string{"1": "on", "3": "on"}, nil, "1", "3")
	land(f.task, map[string]string{"1": "on"}, nil, "1")
	land(sensors, nil, map[string]float64{"1": 900, "3": 1400}, "1", "3")
	land(sensors, nil, map[string]float64{"1": 910}, "1")
	if !f.fanAlarm(t).Active() {
		t.Fatalf("sensor 3 over 1300 and missing: want its alarm held open")
	}
	return f
}

// fanAlarm is the fan-hot alarm on instance 3.
func (f *tableFixture) fanAlarm(t *testing.T) storage.Alarm {
	t.Helper()
	all, err := f.gw.ListAlarms(f.ctx, f.comp, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatalf("list alarms: %v", err)
	}
	for _, a := range all {
		if a.RaisedByRule != nil && *a.RaisedByRule == "fan-hot" && a.Instance() == "3" {
			return a
		}
	}
	t.Fatalf("no fan-hot alarm on 3 among %+v", all)
	return storage.Alarm{}
}

// hasThree reports whether the instance read lists 3 under key.
func (f *tableFixture) hasThree(t *testing.T, key string) bool {
	t.Helper()
	for _, in := range f.instances(t, f.viewer, "")[key].Instances {
		if in.Instance == "3" {
			return true
		}
	}
	return false
}

func TestRemovingARowFromOneTableReadLeavesTheOtherTablesRowAndItsAlarm(t *testing.T) {
	t.Parallel()
	f := twoMissingThrees(t)
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "3")+"?endpoint=http&poll=ports", nil, http.StatusNoContent)
	if f.hasThree(t, "outlet-state") {
		t.Fatalf("outlet 3, removed from the ports table: want it gone")
	}
	if !f.hasThree(t, "fan-speed") {
		t.Fatalf("sensor 3, in the sensors table: want it still listed (missing)")
	}
	if !f.fanAlarm(t).Active() {
		t.Fatalf("the alarm on sensor 3: want it still held, the sensors table's row untouched")
	}
}

func TestRemovingARowFromItsTableReleasesTheAlarmOnThatTablesKey(t *testing.T) {
	t.Parallel()
	f := twoMissingThrees(t)
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "3")+"?endpoint=http&poll=sensors", nil, http.StatusNoContent)
	if f.hasThree(t, "fan-speed") {
		t.Fatalf("sensor 3, removed from the sensors table: want it gone")
	}
	if !f.hasThree(t, "outlet-state") {
		t.Fatalf("outlet 3, in the ports table: want it still listed (missing)")
	}
	a := f.fanAlarm(t)
	if a.Active() {
		t.Fatalf("the alarm on sensor 3: want it cleared with its row, though outlet 3 is still held, got %+v", a)
	}
}

func TestRemovingARowWithNoTableReadEndsItInEveryTable(t *testing.T) {
	t.Parallel()
	f := twoMissingThrees(t)
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "3"), nil, http.StatusNoContent)
	if f.hasThree(t, "outlet-state") || f.hasThree(t, "fan-speed") {
		t.Fatalf("an unscoped remove: want 3 gone from both tables")
	}
	if f.fanAlarm(t).Active() {
		t.Fatalf("an unscoped remove: want the alarm on 3 cleared")
	}
}

func TestARemoveNamingATableReadTheComponentDoesNotHaveIsRefused(t *testing.T) {
	t.Parallel()
	f := twoMissingThrees(t)
	path := f.endPath(f.comp, "3")
	// One without the other names no table read.
	f.c.do(f.operator, http.MethodDelete, path+"?endpoint=http", nil, http.StatusUnprocessableEntity)
	f.c.do(f.operator, http.MethodDelete, path+"?poll=ports", nil, http.StatusUnprocessableEntity)
	// A poll or an endpoint the component has no table read of.
	f.c.do(f.operator, http.MethodDelete, path+"?endpoint=http&poll=nope", nil, http.StatusNotFound)
	f.c.do(f.operator, http.MethodDelete, path+"?endpoint=snmp&poll=ports", nil, http.StatusNotFound)
	// A row the named table does not hold.
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "9")+"?endpoint=http&poll=ports", nil, http.StatusNotFound)
	// Nothing was ended by a refused call.
	if !f.hasThree(t, "outlet-state") || !f.hasThree(t, "fan-speed") || !f.fanAlarm(t).Active() {
		t.Fatalf("after refused removes: want both rows and the alarm as they were")
	}
}
