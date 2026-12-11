package storage_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// sweepRig is a reachability rule with a fire and a clear sustain on bar-1,
// and a batch of its endpoints to drive (#3440).
type sweepRig struct {
	*streakRig
	instances []string
}

func newSweepRig(t *testing.T, endpoints int) *sweepRig {
	t.Helper()
	f := newHealthFixture(t)
	if _, err := f.gw.CreateEventRule(context.Background(), "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "held", SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), FireSustain: 10 * time.Second, Clear: ptrCriteria(criteria("eq", "up")), ClearSustain: 10 * time.Second,
		Severity: "high"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "held")
	r := &sweepRig{streakRig: &streakRig{f: f, name: "held"}}
	for i := range endpoints {
		r.instances = append(r.instances, fmt.Sprintf("ep-%02d", i))
	}
	return r
}

func (r *sweepRig) observeAll(t *testing.T, v string, at time.Time, instances []string) {
	t.Helper()
	var evs []storage.PropertySampleWrite
	for _, in := range instances {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "bar-1", Key: "endpoint-reachable", Instance: in, Value: v, TS: at})
	}
	if err := insertProperties(context.Background(), r.f.gw, evs); err != nil {
		t.Fatal(err)
	}
}

// state is what the rule's evaluations left on bar-1, as comparable lines:
// its open alarms, its firings, its events, its pending streaks and bar-1's
// health.
func (r *sweepRig) state(t *testing.T) string {
	t.Helper()
	var out []string
	for _, q := range []string{
		`select 'alarm ' || regexp_replace(dedup_key, '^rule:[0-9a-f-]+:', '') || ' ' || severity || ' ' || (cleared_at is null)::text from alarm a join component c on c.id = a.component_id
			where c.name = 'bar-1' and a.raised_by_rule_id = (select id from component_event_rule where name = 'held') order by 1`,
		`select 'firing ' || f.instance from component_event_rule_firing f join component_event_rule r on r.id = f.rule_id where r.name = 'held' order by 1`,
		`select 'event ' || coalesce(t.name, '') || ' ' || e.instance from event e left join event_type t on t.id = e.event_type_id
			where e.source_rule = 'held' order by 1`,
		`select 'streak ' || s.instance || ' ' || s.pending from component_event_rule_state s join component_event_rule r on r.id = s.rule_id where r.name = 'held' order by 1`,
		`select 'health ' || (value #>> '{}') || ' ' || coalesce(cause, '') from property p join component c on c.id = p.component_id
			where c.name = 'bar-1' and p.provenance = 'calculated' and p.property_type_id = (select id from property_type where name = 'health')
			order by p.id desc limit 1`,
	} {
		rows, err := r.f.conn.Query(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				t.Fatal(err)
			}
			out = append(out, l)
		}
		rows.Close()
	}
	return strings.Join(out, "\n")
}

// A sweep acting on a batch of due streaks fires and clears exactly as acting
// on them one at a time did (#3440): every endpoint held down past the
// sustain fires, every one back up past it clears, and one that came back
// before its sustain ran is left alone.
func TestABatchOfDueStreaksActsAsOneAtATimeDid(t *testing.T) {
	t.Parallel()
	run := func(serial bool) string {
		r := newSweepRig(t, 12)
		sweep := func(at time.Time) {
			t.Helper()
			var err error
			if serial {
				err = r.f.gw.ExportSweepStreaksSerially(context.Background(), at)
			} else {
				err = r.f.gw.SweepEventRules(context.Background(), at)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		t0 := time.Now().UTC()
		r.observeAll(t, "down", t0, r.instances)
		// One endpoint is back before its fire sustain runs.
		r.observeAll(t, "up", t0, r.instances[11:])
		sweep(time.Now().UTC().Add(11 * time.Second))
		fired := r.state(t)
		// Five come back; their clears are due a sustain later.
		r.observeAll(t, "up", time.Now().UTC(), r.instances[:5])
		sweep(time.Now().UTC().Add(11 * time.Second))
		return fired + "\n--\n" + r.state(t)
	}
	batch, serial := run(false), run(true)
	if batch != serial {
		t.Fatalf("the batched sweep left\n%s\n\none at a time left\n%s", batch, serial)
	}
	if !strings.Contains(batch, "alarm ") || !strings.Contains(batch, "true") || !strings.Contains(batch, "false") {
		t.Fatalf("the fixture neither fired nor cleared:\n%s", batch)
	}
}

// A sweep acts on its due streaks a batch a transaction, not one transaction
// a streak (#3440): forty due fires commit once.
func TestASweepActsOnItsDueStreaksABatchATransaction(t *testing.T) {
	t.Parallel()
	r := newSweepRig(t, 40)
	t0 := time.Now().UTC()
	r.observeAll(t, "down", t0, r.instances)
	counter := querycount.New()
	cg, err := storage.NewPG(context.Background(), r.f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cg.Close)
	if err := cg.SweepEventRules(context.Background(), time.Now().UTC().Add(11*time.Second)); err != nil {
		t.Fatal(err)
	}
	commits := 0
	for _, s := range counter.Summary() {
		if strings.HasPrefix(s, "commit") {
			commits++
		}
	}
	if got := r.open(t); got != 40 {
		t.Fatalf("%d alarms open after the sweep, want 40", got)
	}
	if commits > 2 {
		t.Fatalf("the sweep committed %d transactions for 40 due streaks, want one a batch", commits)
	}
}

// The sweep and the pipeline's system pass take their health locks in one
// order (#3440): rounds of a sweep raising and clearing component alarms on
// the members of systems in one location, run while the system pass raises
// and clears those systems' own alarms, leave the database's deadlock count
// where it was.
func TestTheSweepAndTheSystemPassNeverDeadlock(t *testing.T) {
	t.Parallel()
	const systems = 12
	bf := newRuleBenchFull(t, systems, 0, false)
	ctx := bf.ctx
	all := scope.Set{All: true}
	if _, err := bf.gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, bf.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `update system set location_id = (select id from location where name = 'hq') where name like 'bench-room-%'`); err != nil {
		t.Fatal(err)
	}
	if _, err := bf.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "dark", SampleKey: "signal-state",
		Fire: criteria("eq", "absent"), FireSustain: time.Second, Clear: ptrCriteria(criteria("eq", "present")), ClearSustain: time.Second,
		Severity: "high"}, all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, bf.gw, "dark")
	pl := storage.NewPipeline(bf.gw, storage.PipelineOptions{})
	deadlocks := func() int {
		var n int
		if err := conn.QueryRow(ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	for round, v := range []string{"absent", "present", "absent", "present", "absent", "present"} {
		var evs []storage.PropertySampleWrite
		for _, p := range bf.projectors {
			evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: p, Key: "signal-state", Value: v, TS: time.Now().UTC()})
		}
		if err := bf.gw.InsertPropertySamples(ctx, storage.PushWriter(), evs); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(2 * time.Second)
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() { defer wg.Done(); errs <- bf.gw.SweepEventRules(ctx, at) }()
		go func() { defer wg.Done(); errs <- pl.SystemTick(ctx) }()
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
	if got := deadlocks() - before; got != 0 {
		t.Fatalf("%d deadlocks between the sweep and the system pass, want none", got)
	}
	var raised, open int
	if err := conn.QueryRow(ctx, `select count(*), count(*) filter (where a.cleared_at is null) from alarm a
		join component_event_rule r on r.id = a.raised_by_rule_id where r.name = 'dark'`).Scan(&raised, &open); err != nil {
		t.Fatal(err)
	}
	if raised != 3*systems*2 || open != 0 {
		t.Fatalf("the sweep raised %d alarms and left %d open, want %d raised and none open", raised, open, 3*systems*2)
	}
}
