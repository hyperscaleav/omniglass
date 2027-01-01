package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// A metric or property type with stored values is not deleted (#4550,
// ADR-4550): the values stay readable, and a value that lands while the delete
// runs is kept too.

// typed is a rig with a custom metric type or property type, trouble.
func typed(t *testing.T, metric bool) *endedRig {
	t.Helper()
	r := newEndedRig(t)
	var err error
	if metric {
		_, err = r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	} else {
		_, err = r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "trouble", DataType: "string"})
	}
	r.must(err)
	return r
}

// store lands one value of trouble on codec-2, and returns the write's error.
func (r *endedRig) store(metric bool) error {
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter()}
	if metric {
		b.Metrics = []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"], Key: "trouble", Value: 7, Source: "feed", TS: time.Now().UTC()}}
	} else {
		b.Properties = []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"], Key: "trouble", Value: "bad", Source: "feed", TS: time.Now().UTC()}}
	}
	_, err := r.gw.LandBatch(r.ctx, b)
	return err
}

func (r *endedRig) deleteType(metric bool) error {
	if metric {
		return r.gw.DeleteMetricType(r.ctx, "", "trouble")
	}
	return r.gw.DeletePropertyType(r.ctx, "", "trouble")
}

// kept is how many stored values of trouble can still be read with their type.
func (r *endedRig) kept(metric bool) int {
	if metric {
		return r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id join metric_type t on t.id = s.metric_type_id where t.name = 'trouble'`)
	}
	return r.count(`select count(*) from property p join property_type t on t.id = p.property_type_id where t.name = 'trouble'`)
}

func (r *endedRig) wantRefused(err error, want string) {
	r.t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		r.t.Fatalf("delete: %v, want a refusal saying %q", err, want)
	}
}

var lanes = map[string]bool{"metric": true, "property": false}

func eachLane(t *testing.T, run func(t *testing.T, r *endedRig, metric bool)) {
	t.Helper()
	for name, metric := range lanes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, typed(t, metric), metric)
		})
	}
}

func TestTypeWithStoredValuesIsNotDeleted(t *testing.T) {
	t.Parallel()
	eachLane(t, func(t *testing.T, r *endedRig, metric bool) {
		r.must(r.store(metric))
		r.settled()
		r.wantRefused(r.deleteType(metric), "has stored values")
		if n := r.kept(metric); n != 1 {
			t.Fatalf("%d values readable, want 1", n)
		}
		// The component leaving its system takes no history with it.
		r.must(r.gw.RemoveMember(r.ctx, "", "room", "codec-2", all, all, all, all))
		r.wantRefused(r.deleteType(metric), "has stored values")
	})
}

// A component's delete takes its values with it, so they no longer hold the type.
func TestTypeOfADeletedComponentsValuesIsDeleted(t *testing.T) {
	t.Parallel()
	eachLane(t, func(t *testing.T, r *endedRig, metric bool) {
		r.must(r.store(metric))
		r.settled()
		r.must(r.gw.DeleteComponent(r.ctx, "", "codec-2", all, all, storage.Edits{Components: all, Systems: all}))
		r.must(r.deleteType(metric))
	})
}

func TestTypeWhoseValuesAgedOutIsDeleted(t *testing.T) {
	t.Parallel()
	eachLane(t, func(t *testing.T, r *endedRig, metric bool) {
		r.must(r.store(metric))
		r.settled()
		if metric {
			mustExec(t, r.conn, `delete from metric`)
		} else {
			mustExec(t, r.conn, `delete from property where property_type_id in (select id from property_type where name = 'trouble')`)
		}
		r.must(r.deleteType(metric))
		if metric {
			if n := r.count(`select count(*) from metric_series`); n != 0 {
				t.Fatalf("%d series left of a deleted type", n)
			}
		}
	})
}

// A metric's history outlives its raw samples, in the rollup, and a command's
// intended value is kept beside them.
func TestTypeWithOnlyOlderOrIntendedValuesIsNotDeleted(t *testing.T) {
	t.Parallel()
	for name, sql := range map[string]string{
		"rollup": `insert into metric_trend (series_id, hour, count, min, max, sum, first, last) select id, date_trunc('hour', now()), 1, 7, 7, 7, 7, 7 from metric_series`,
		"blocks": `insert into metric_block (series_id, span_start, span, n, offset_ms, value) select id, date_trunc('day', now()), 'day', 1, '{0}', '{7}' from metric_series`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := typed(t, true)
			r.must(r.store(true))
			r.settled()
			mustExec(t, r.conn, sql)
			mustExec(t, r.conn, `delete from metric`)
			r.wantRefused(r.deleteType(true), "has stored values")
		})
	}
}

// An alarm can stay open after the values that opened it have aged out.
func TestTypeWithAnOpenAlarmIsNotDeleted(t *testing.T) {
	t.Parallel()
	for name, system := range map[string]bool{"event rule": false, "system rule": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := typed(t, true)
			if system {
				r.systemAlarm("room", `any(members, #["trouble"] > 0)`)
			} else {
				_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "e", SampleKey: "trouble", Fire: exprCriteria(`value > 0`), Severity: "high", FireEventType: "rule-fired"}, all)
				r.must(err)
				bindComponents(t, r.gw, "e", "codec-2")
			}
			r.must(r.store(true))
			r.settled()
			if r.alarms() == 0 {
				t.Fatal("no alarm open")
			}
			r.wantRefused(r.deleteType(true), "has stored values")
			mustExec(t, r.conn, `delete from metric`)
			r.wantRefused(r.deleteType(true), "alarm")
		})
	}
}

// The database holds the rule, whatever deletes the type.
func TestTheDatabaseKeepsATypeWithValues(t *testing.T) {
	t.Parallel()
	eachLane(t, func(t *testing.T, r *endedRig, metric bool) {
		r.must(r.store(metric))
		table := map[bool]string{true: "metric_type", false: "property_type"}[metric]
		if _, err := r.conn.Exec(r.ctx, `delete from `+table+` where name = 'trouble'`); err == nil {
			t.Fatal("the database deleted a type that has values")
		}
		if n := r.kept(metric); n != 1 {
			t.Fatalf("%d values readable, want 1", n)
		}
	})
}

// A value that lands between the delete's check and its delete: the writer is
// held inside its transaction, after its insert, by a trigger that takes a lock
// the test holds.
func TestAValueLandingBesideATypeDeleteIsKept(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ metric, series bool }{
		"a metric's first value":     {metric: true},
		"a series that had aged out": {metric: true, series: true},
		"a property's first value":   {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := typed(t, c.metric)
			table := map[bool]string{true: "metric", false: "property"}[c.metric]
			if c.series {
				r.must(r.store(true))
				r.settled()
				mustExec(t, r.conn, `delete from metric`)
			}
			holdInserts(t, r, table, "after insert")
			wrote := make(chan error, 1)
			go func() { wrote <- r.store(c.metric) }()
			r.waitBlocked(1)
			deleted := make(chan error, 1)
			go func() { deleted <- r.deleteType(c.metric) }()
			r.waitBlocked(2)
			mustExec(t, r.conn, `select pg_advisory_unlock(4550)`)
			r.must(<-wrote)
			if err := <-deleted; err == nil {
				t.Fatal("the type was deleted while a value landed")
			}
			if n := r.kept(c.metric); n != 1 {
				t.Fatalf("%d values readable, want 1", n)
			}
		})
	}
}

// A value that arrives while the delete is under way is refused, not left with
// no series or type.
func TestAValueArrivingDuringATypeDeleteIsNotOrphaned(t *testing.T) {
	t.Parallel()
	r := typed(t, true)
	r.must(r.store(true))
	r.settled()
	mustExec(t, r.conn, `delete from metric`)
	holdInserts(t, r, "metric_type", "before delete")
	deleted := make(chan error, 1)
	go func() { deleted <- r.deleteType(true) }()
	r.waitBlocked(1)
	wrote := make(chan error, 1)
	go func() { wrote <- r.store(true) }()
	r.waitBlocked(2)
	mustExec(t, r.conn, `select pg_advisory_unlock(4550)`)
	r.must(<-deleted)
	<-wrote
	if n := r.count(`select count(*) from metric`); n != 0 {
		t.Fatalf("%d samples landed for a deleted type", n)
	}
}

// A delete that cannot get a moment with no value being stored gives up.
func TestATypeDeleteGivesUpWhileValuesAreBeingStored(t *testing.T) {
	t.Parallel()
	r := typed(t, true)
	mustExec(t, r.conn, `begin`)
	mustExec(t, r.conn, `lock table metric_series in row exclusive mode`)
	if err := r.deleteType(true); !errors.Is(err, storage.ErrTypeBusy) {
		t.Fatalf("delete: %v, want ErrTypeBusy", err)
	}
	mustExec(t, r.conn, `rollback`)
	r.must(r.deleteType(true))
}

// holdInserts has every write of the kind on table wait for advisory lock 4550,
// which the test holds.
func holdInserts(t *testing.T, r *endedRig, table, kind string) {
	t.Helper()
	mustExec(t, r.conn, `create function hold_4550() returns trigger language plpgsql as $f$ begin
		perform pg_advisory_xact_lock(4550); return coalesce(new, old); end $f$`)
	mustExec(t, r.conn, `create trigger hold_4550 `+kind+` on `+table+` for each row execute function hold_4550()`)
	mustExec(t, r.conn, `select pg_advisory_lock(4550)`)
}

// waitBlocked waits until n sessions of this database wait on a lock.
func (r *endedRig) waitBlocked(n int) {
	r.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var got int
		r.must(r.conn.QueryRow(r.ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&got))
		if got >= n {
			return
		}
	}
	r.t.Fatalf("fewer than %d sessions waiting on a lock", n)
}

// A property type that names unlinked records is not deleted: the delete would
// take the records, and what they reported with them.
func TestAKeyTypeWhoseRecordsHoldValuesIsNotDeleted(t *testing.T) {
	t.Parallel()
	r := typed(t, false)
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "load", DataType: "float"})
	r.must(err)
	mustExec(t, r.conn, `insert into service_record (service_id, key_id, value, has_values) select $1::uuid, id, 'x', true from property_type where name = 'trouble'`, r.ids["cloud"])
	mustExec(t, r.conn, `insert into metric_series (metric_type_id, owner_kind, record_id, upstream_component_id, provenance, source)
		select t.id, 'record', s.id, s.service_id, 'observed', 'cloud' from metric_type t, service_record s where t.name = 'load'`)
	mustExec(t, r.conn, `insert into metric (series_id, value) select id, 1 from metric_series`)
	r.wantRefused(r.deleteType(false), "has stored values")
	if _, err := r.conn.Exec(r.ctx, `delete from property_type where name = 'trouble'`); err == nil {
		t.Fatal("the database deleted a key type whose records exist")
	}
	// A record with nothing kept goes with its key.
	mustExec(t, r.conn, `delete from metric_series`)
	mustExec(t, r.conn, `update service_record set has_values = false`)
	r.must(r.deleteType(false))
}

// A type delete, refused for its stored values and done for a type with none,
// beside a fleet's values of another type (#4550).
func TestQueryCostOfDeletingAType(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ metric, used bool }{
		"refuse a metric type with stored values":             {metric: true, used: true},
		"delete an unused metric type beside stored values":   {metric: true},
		"refuse a property type with stored values":           {used: true},
		"delete an unused property type beside stored values": {},
	} {
		t.Run(name, func(t *testing.T) {
			querycost.Check(t, querycost.Path{
				Name: name,
				Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
					ctx := context.Background()
					gw := db.Gateway(t)
					if err := seed.Run(ctx, gw); err != nil {
						t.Fatal(err)
					}
					for _, n := range []string{"used", "unused"} {
						var err error
						if c.metric {
							_, err = gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: n, DataType: "float"})
						} else {
							_, err = gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: n, DataType: "string"})
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					db.Exec(t, `insert into component (name, product_id) select 'c-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
					if c.metric {
						db.Exec(t, `insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source)
							select t.id, 'component', c.id, 'observed', 'feed' from metric_type t, component c where t.name = 'used' and c.name like 'c-%'`)
						db.Exec(t, `insert into metric (series_id, ts, value) select s.id, now() - n * interval '1 second', n from metric_series s, generate_series(1, 100) n`)
					} else {
						db.Exec(t, `insert into property (owner_kind, component_id, property_type_id, provenance, source, value, ts)
							select 'component', c.id, t.id, 'observed', 'feed', to_jsonb(n), now() - n * interval '1 second'
							from property_type t, component c, generate_series(1, 100) n where t.name = 'used' and c.name like 'c-%'`)
					}
					db.Exec(t, `analyze`)
					return func() error {
						typ := map[bool]string{true: "used", false: "unused"}[c.used]
						var err error
						if c.metric {
							err = gw.DeleteMetricType(ctx, "", typ)
						} else {
							err = gw.DeletePropertyType(ctx, "", typ)
						}
						var held *storage.TypeHeldError
						if c.used && errors.As(err, &held) {
							return nil
						}
						if c.used {
							return fmt.Errorf("delete of a used type: %v, want a refusal", err)
						}
						return err
					}
				},
			})
		})
	}
}

// A delete that waits on a later lock gives up too, and lets the values it was
// holding back land (#4550).
func TestATypeDeleteHeldByALaterLockLetsValuesLand(t *testing.T) {
	t.Parallel()
	r := typed(t, true)
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "load", DataType: "float"})
	r.must(err)
	holder, err := pgx.Connect(r.ctx, r.conn.Config().ConnString())
	r.must(err)
	defer func() { _ = holder.Close(r.ctx) }()
	mustExec(t, holder, `begin`)
	mustExec(t, holder, `select 1 from correlation_rule_version for update`)

	deleted := make(chan error, 1)
	go func() { deleted <- r.deleteType(true) }()
	r.waitBlocked(1)
	landed := make(chan error, 1)
	go func() {
		_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: r.ids["codec-2"], Key: "load", Value: 1, Source: "feed", TS: time.Now().UTC()}}})
		landed <- err
	}()
	limit := time.After(30 * time.Second)
	for range 2 {
		select {
		case err := <-landed:
			r.must(err)
		case err := <-deleted:
			if !errors.Is(err, storage.ErrTypeBusy) {
				t.Fatalf("delete: %v, want ErrTypeBusy", err)
			}
		case <-limit:
			t.Fatal("the delete still holds the metric series after 30s")
		}
	}
	mustExec(t, holder, `rollback`)
	r.must(r.deleteType(true))
}
