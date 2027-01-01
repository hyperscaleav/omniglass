package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// switchOfRows is a component, sw, whose table reported rows ports, all but one
// then left out of a read so the sweep can end them, and with readers a calc
// rule and a system rule over them.
func switchOfRows(t testing.TB, db *querycost.DB, rows int, readers bool) *storage.PG {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	gw := db.Gateway(t)
	must(seed.Run(ctx, gw))
	gw.EventKicks()
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "sw"}, all, all, all, all, all)
	must(err)
	_, err = gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all)
	must(err)
	_, err = gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-table", Label: "Rack table", Version: "1.0.0", Spec: tableSpec("fans")})
	must(err)
	name, node, c := "rack-table", "edge-t", "sw"
	_, err = gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all)
	must(err)
	if readers {
		_, err = gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room"}, all, all, all)
		must(err)
		must(gw.AddMember(ctx, "", "room", "sw", all, all, all, all))
		_, err = gw.SetSystemSlot(ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
		must(err)
		must(gw.AssignSlot(ctx, "", "room", "seat", "sw", all, all, all, all))
		_, err = gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
		must(err)
		_, err = gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
			Inputs: []rules.CalcInput{{Alias: "n", Key: "fan-speed"}}, Reduce: rules.CalcReduce{Expr: `max(n)`}, OutputKey: "trouble"}, all)
		must(err)
		_, err = gw.BindCalcRuleUnfit(ctx, "component", "trouble", storage.CalcRulePoint{Component: "sw"}, storage.CalcRuleOverrides{})
		must(err)
		fire := `slot.seat["fan-speed"]["f1"] > 1000`
		_, err = gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "room-in-trouble", FireCriteria: &fire,
			Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Trouble"), BindSystem: "room",
			ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
		must(err)
	}
	var task, outpost string
	must(db.Conn.QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = 'edge-t') from task t
		join endpoint e on e.id = t.endpoint_id where e.component = $1::uuid and t.spec->>'function' = 'fans'`, comp.ID).Scan(&task, &outpost))
	w := storage.OutpostWriter(comp.ID, "http")
	w.Outpost = outpost
	for read, upTo := range []int{rows, 1} {
		g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{}}
		for i := 1; i <= upTo; i++ {
			in := fmt.Sprintf("f%d", i)
			g.TableRead.Instances = append(g.TableRead.Instances, in)
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: comp.ID, Key: "fan-speed",
				Instance: in, Source: "http", Value: 1400, TS: time.Now().UTC()})
		}
		res, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("rows-%d", read), Groups: []storage.IngestGroup{g}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land read %d: %+v %v", read, res, err)
		}
	}
	db.Exec(t, `delete from component_calc_rule_pending`)
	db.Exec(t, `delete from system_event_rule_due`)
	return gw
}

// The sweep ends a table's missing rows in statements over all of them, not one
// a row, and a fleet with no rule that reads the table marks nothing. What was
// lost is written down all the same.
func TestQueryCostOfEndingTheRowsOfATable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		readers bool
	}{{"end the rows of a table no rule reads", false}, {"end the rows of a table rules read", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			querycost.Check(t, querycost.Path{
				Name:  c.name,
				Items: 1000,
				Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
					gw := switchOfRows(t, db, items, c.readers)
					return func() error {
						_, err := gw.EndTableInstances(context.Background(), time.Now().Add(8*24*time.Hour))
						return err
					}
				},
				Verify: func(t testing.TB, db *querycost.DB, items int) {
					var ended, marked, lost int
					if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from table_instance where ended_at is not null),
						(select count(*) from component_calc_rule_pending) + (select count(*) from system_event_rule_due),
						(select count(*) from value_lost)`).Scan(&ended, &marked, &lost); err != nil {
						t.Fatal(err)
					}
					if want := map[bool]int{false: 0, true: 2}[c.readers]; ended != items-1 || marked != want {
						t.Errorf("%d rows ended and %d rules marked, want %d and %d", ended, marked, items-1, want)
					}
					if lost != items-1 {
						t.Errorf("%d losses written down, want %d", lost, items-1)
					}
				},
			})
		})
	}
}

// Readings arriving is the busy path: a read of a table strikes what came back
// in the statement that records it, and marks nothing when no row had ended.
func TestQueryCostOfReadingATableWithNothingEnded(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "read a table with no row ended",
		Items: 1000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := switchOfRows(t, db, items, true)
			ctx := context.Background()
			var task, outpost, comp string
			if err := db.Conn.QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = 'edge-t'), e.component::text
				from task t join endpoint e on e.id = t.endpoint_id where t.spec->>'function' = 'fans'`).Scan(&task, &outpost, &comp); err != nil {
				t.Fatal(err)
			}
			w := storage.OutpostWriter(comp, "http")
			w.Outpost = outpost
			g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{}}
			for i := 1; i <= items; i++ {
				g.TableRead.Instances = append(g.TableRead.Instances, fmt.Sprintf("f%d", i))
			}
			return func() error {
				_, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "again", Groups: []storage.IngestGroup{g}})
				return err
			}
		},
	})
}

// Retention drops a switch's ended rows and what was written down as lost of
// them, in statements over all of them.
func TestQueryCostOfPruningTheEndedRowsOfATable(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "prune the ended rows of a table rules read",
		Items: 1000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := switchOfRows(t, db, items, true)
			ctx := context.Background()
			if _, err := gw.EndTableInstances(ctx, time.Now().Add(8*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `delete from metric`)
			return func() error {
				_, err := gw.PruneEndedInstances(ctx, time.Now().Add(30*24*time.Hour), 10000)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var lost int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from value_lost`).Scan(&lost); err != nil {
				t.Fatal(err)
			}
			if lost != 0 {
				t.Errorf("%d losses left after the prune, want none", lost)
			}
		},
	})
}

// A port that flaps leaves a long property history. Ending its row reads who
// still gives the value off each observer's newest row, not off every change.
func TestQueryCostOfEndingRowsWithALongPropertyHistory(t *testing.T) {
	t.Parallel()
	const ports = 48
	querycost.Check(t, querycost.Path{
		Name:  "end 48 rows with a long property history",
		Items: 10000,
		Setup: func(t testing.TB, db *querycost.DB, transitions int) func() error {
			gw := switchOfRows(t, db, ports+1, false)
			db.Exec(t, fmt.Sprintf(`insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 second', 'component', c.id, k.id, 'f' || i,
					to_jsonb(case when n %% 2 = 0 then 'on' else 'off' end), 'observed', 'http'
				from component c, property_type k, generate_series(2, %d) i, generate_series(1, %d) n
				where c.name = 'sw' and k.name = 'power-state'`, ports+1, transitions))
			db.Exec(t, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
				select distinct component_id, property_type_id, instance, provenance, source, now() from property`)
			db.Exec(t, `analyze property`)
			return func() error {
				_, err := gw.EndTableInstances(context.Background(), time.Now().Add(8*24*time.Hour))
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, _ int) {
			var lost int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from value_lost v join property_type k on k.id = v.property_type_id
				where k.name = 'power-state'`).Scan(&lost); err != nil {
				t.Fatal(err)
			}
			if lost != ports {
				t.Errorf("%d property losses written down, want %d", lost, ports)
			}
		},
	})
}
