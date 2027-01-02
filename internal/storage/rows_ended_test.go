package storage_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A table row that ends is removed data (#4548): the calculated values and
// system rules that read it are evaluated on what is left.

// rowLane is one lane's table key, and how each kind of rule asks whether a
// row of it is in trouble.
type rowLane struct {
	name, key string
	one       string // an event rule's criteria
	calc      string // a calc rule's reduce over the rows
	row       string // a system rule's criteria on one row, over %s
}

var rowLanes = []rowLane{
	{"metric", "fan-speed", `value > 1000`, `max(n) > 1000 ? 1.0 : 0.0`, `slot.seat["fan-speed"]["%s"] > 1000`},
	{"property", "power-state", `value == "off"`, `any(n, # == "off") ? 1.0 : 0.0`, `slot.seat["power-state"]["%s"] == "off"`},
}

var rowReaders = []string{"event", "calc", "system", "syscalc"}

type endRowRig struct {
	*tableRig
	lane rowLane
	// single has calc rules computed one owner at a time, not in a batch.
	single bool
}

// newEndRowRig is a component whose table reports a metric and a property of
// each row, seated in the system room.
func newEndRowRig(t *testing.T, lane rowLane) *endRowRig {
	t.Helper()
	r := &endRowRig{tableRig: newTableRig(t), lane: lane}
	spec := strings.Replace(string(tableSpec("fans")), `"emits": [`, `"emits": [{"name": "power-state", "extract": {"jsonpath": "p"}}, `, 1)
	_, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: []byte(spec)})
	r.must(t, err)
	r.must(t, r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and t.spec->>'function' = 'fans'`, r.comp).Scan(&r.task))
	_, err = r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "room"}, all, all, all)
	r.must(t, err)
	r.must(t, r.gw.AddMember(r.ctx, "", "room", "rack-t", all, all, all, all))
	_, err = r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(t, err)
	r.must(t, r.gw.AssignSlot(r.ctx, "", "room", "seat", "rack-t", all, all, all, all))
	return r
}

func (r *endRowRig) must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ports lands one complete read of the table: each row named, in trouble or
// not.
func (r *endRowRig) ports(t *testing.T, rows map[string]bool) {
	t.Helper()
	r.seq++
	ts := r.base.Add(time.Duration(r.seq) * time.Second)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{}}
	for in, bad := range rows {
		speed, power := 10.0, "on"
		if bad {
			speed, power = 1400, "off"
		}
		g.TableRead.Instances = append(g.TableRead.Instances, in)
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
			Instance: in, Source: "http", Value: speed, TS: ts})
		g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "power-state",
			Instance: in, Source: "http", Value: power, TS: ts})
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("ports-%d", r.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land read %d: %+v %v", r.seq, res, err)
	}
	r.settle(t)
}

func (r *endRowRig) settle(t *testing.T) {
	t.Helper()
	for range 4 {
		r.must(t, r.gw.EventTick(r.ctx))
		if r.single {
			_, err := r.gw.DrainCalcPending(r.ctx, 1000)
			r.must(t, err)
		}
		_, err := r.gw.CalcTick(r.ctx)
		r.must(t, err)
		r.must(t, r.gw.SettleRecordValues(r.ctx))
		r.must(t, r.gw.EventTick(r.ctx))
		r.must(t, r.gw.SweepEventRules(r.ctx, time.Now()))
	}
}

func (r *endRowRig) eventRule(t *testing.T, key, fire string) {
	t.Helper()
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "e", SampleKey: key, Fire: exprCriteria(fire),
		Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(t, err)
	bindComponents(t, r.gw, "e", "rack-t")
}

func (r *endRowRig) systemRule(t *testing.T, fire string) {
	t.Helper()
	_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{Name: "room-in-trouble", FireCriteria: &fire,
		Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Trouble"), BindSystem: "room",
		ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
	r.must(t, err)
}

func (r *endRowRig) calcRule(t *testing.T, owner, key, instance, reduce string) {
	t.Helper()
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	r.must(t, err)
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: owner,
		Inputs: []rules.CalcInput{{Alias: "n", Key: key, Instance: instance}}, Reduce: rules.CalcReduce{Expr: reduce}, OutputKey: "trouble"}, all)
	r.must(t, err)
	point := storage.CalcRulePoint{Component: "rack-t"}
	if owner == rules.OwnerSystem {
		point = storage.CalcRulePoint{System: "room"}
	}
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, owner, "trouble", point, storage.CalcRuleOverrides{})
	r.must(t, err)
}

// reads has one kind of rule read the rows: "any" row, or the row named.
func (r *endRowRig) reads(t *testing.T, reader, row string) {
	t.Helper()
	switch reader {
	case "event":
		r.eventRule(t, r.lane.key, r.lane.one)
	case "calc":
		r.calcRule(t, rules.OwnerComponent, r.lane.key, row, r.lane.calc)
		r.eventRule(t, "trouble", `value > 0`)
	case "system":
		if row != "" {
			r.systemRule(t, fmt.Sprintf(r.lane.row, row))
		} else {
			r.systemRule(t, fmt.Sprintf(r.lane.row, "f1")+" || "+fmt.Sprintf(r.lane.row, "f2"))
		}
	case "syscalc":
		r.calcRule(t, rules.OwnerSystem, r.lane.key, row, r.lane.calc)
		r.systemRule(t, `system["trouble"] > 0`)
	}
}

func (r *endRowRig) alarms(t *testing.T, when string, want int) {
	t.Helper()
	var n int
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from alarm a where a.cleared_at is null
		and (a.raised_by_rule_id is not null or a.system_event_rule_id is not null)`).Scan(&n))
	if n != want {
		t.Errorf("%s: %d open, want %d", when, n, want)
	}
}

func (r *endRowRig) endsRow(t *testing.T, how, row string, rest map[string]bool) {
	t.Helper()
	switch how {
	case "hand":
		_, err := r.gw.EndInstance(r.ctx, "", "rack-t", row, nil, all, all)
		r.must(t, err)
	case "expired":
		r.ports(t, rest)
		r.ends(t, time.Now().Add(8*24*time.Hour))
	}
	r.settle(t)
}

func eachReader(t *testing.T, readers []string, run func(t *testing.T, r *endRowRig, reader string)) {
	for _, lane := range rowLanes {
		for _, reader := range readers {
			t.Run(reader+"/"+lane.name, func(t *testing.T) {
				t.Parallel()
				run(t, newEndRowRig(t, lane), reader)
			})
		}
	}
}

func TestAnEndedRowClosesTheAlarmsThatReadIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"hand", "expired", "table_gone"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			eachReader(t, rowReaders, func(t *testing.T, r *endRowRig, reader string) {
				r.reads(t, reader, "f2")
				rest := map[string]bool{"f1": false}
				r.ports(t, map[string]bool{"f1": false, "f2": true})
				r.alarms(t, "reported", 1)
				if how == "table_gone" {
					_, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: []byte(strings.Replace(string(tableSpec("fans")), `"name": "fans"`, `"name": "fans2"`, 1))})
					r.must(t, err)
					r.ends(t, time.Now())
					r.settle(t)
				} else {
					r.endsRow(t, how, "f2", rest)
				}
				r.alarms(t, "ended", 0)
			})
		})
	}
}

// A rule over every row keeps its alarm while a row that is left trips it.
func TestAnEndedRowKeepsTheAlarmAnotherRowStillTrips(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders, func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "")
		r.ports(t, map[string]bool{"f1": true, "f2": true})
		// An event rule raises one alarm for each row.
		open := 1
		if reader == "event" {
			open = 2
		}
		r.alarms(t, "reported", open)
		r.endsRow(t, "hand", "f2", nil)
		r.alarms(t, "one of two ended", 1)
		r.endsRow(t, "hand", "f1", nil)
		r.alarms(t, "both ended", 0)
	})
}

// A row a read does not list is late, not gone: its reading still counts when
// another row ends.
func TestALateRowStillCountsWhenAnotherRowEnds(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders, func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "")
		r.ports(t, map[string]bool{"f1": true, "f2": false})
		r.alarms(t, "reported", 1)
		r.ports(t, map[string]bool{"f2": false})
		r.alarms(t, "f1 is late", 1)
		r.endsRow(t, "hand", "f2", nil)
		r.alarms(t, "f2 ended while f1 is late", 1)
	})
}

// A switch's worth of rows ending in one pass of the sweep.
func TestManyRowsEndingAtOnceCloseTheirAlarms(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "")
		rows := map[string]bool{"f0": false}
		for i := 1; i <= 48; i++ {
			rows[fmt.Sprintf("f%d", i)] = true
		}
		r.ports(t, rows)
		r.alarms(t, "reported", 1)
		r.ports(t, map[string]bool{"f0": false})
		if n := r.ends(t, time.Now().Add(8*24*time.Hour)).Expired; n != 48 {
			t.Fatalf("ended %d rows, want 48", n)
		}
		r.settle(t)
		r.alarms(t, "48 ended", 0)
	})
}

// A server that stops between the end and the rules leaves the loss written
// down, and the next sweep runs them.
func TestTheSweepRunsTheRulesAServerStoppedBefore(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "f2")
		r.ports(t, map[string]bool{"f1": false, "f2": true})
		r.alarms(t, "reported", 1)
		r.must(t, storage.ExportEndRowOnly(r.ctx, r.gw, r.comp, "f2", time.Now()))
		r.ends(t, time.Now())
		r.settle(t)
		r.alarms(t, "swept", 0)
	})
}

// A row that comes back is read again, and its alarm opens again. Gone late
// after that, it is not taken for removed.
func TestARowThatReturnsIsReadAgain(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "f2")
		r.ports(t, map[string]bool{"f1": false, "f2": true})
		r.endsRow(t, "hand", "f2", nil)
		r.alarms(t, "ended", 0)
		r.ports(t, map[string]bool{"f1": false, "f2": true})
		r.alarms(t, "returned", 1)
		r.ports(t, map[string]bool{"f1": true})
		r.alarms(t, "late", 1)
	})
}

// Retention drops what was written down as lost with the row it drops.
func TestPruningAnEndedRowDropsItsLoss(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[0])
	r.reads(t, "calc", "f2")
	r.ports(t, map[string]bool{"f1": false, "f2": true})
	r.endsRow(t, "hand", "f2", nil)
	lost := func() (n int) {
		r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from value_lost where instance = 'f2'`).Scan(&n))
		return n
	}
	if lost() == 0 {
		t.Fatal("nothing written down for the ended row")
	}
	_, err := r.conn.Exec(r.ctx, `delete from metric`)
	r.must(t, err)
	n, err := r.gw.PruneEndedInstances(r.ctx, time.Now().Add(time.Hour), 100)
	r.must(t, err)
	if n != 1 || lost() != 0 {
		t.Errorf("pruned %d rows and %d losses are left, want 1 and 0", n, lost())
	}
}

// A rule that does not read the table is not evaluated when its rows end.
func TestAnEndedRowRunsOnlyTheRulesThatReadIt(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[0])
	r.calcRule(t, rules.OwnerComponent, "participant-count", "", `max(n)`)
	r.systemRule(t, `slot.seat["participant-count"] > 10`)
	r.ports(t, map[string]bool{"f1": false, "f2": true})
	_, err := r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all)
	r.must(t, err)
	var calcs, systems int
	r.must(t, r.conn.QueryRow(r.ctx, `select (select count(*) from component_calc_rule_pending), (select count(*) from system_event_rule_due)`).Scan(&calcs, &systems))
	if calcs != 0 || systems != 0 {
		t.Errorf("marked %d calc rules and %d systems, want none", calcs, systems)
	}
}
