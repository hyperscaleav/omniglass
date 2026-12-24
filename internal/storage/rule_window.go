package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// ruleHistory is what a rule's criteria read of one series beyond its newest
// sample (#1985): the series' window, oldest first, and its age in seconds.
// Each is read only for a rule whose criteria read it.
type ruleHistory struct {
	window []rules.Point
	age    float64
	// waits is that the component's values are still changing hands
	// (waitsSQL), so what was read of the past may be half of it: the rule
	// does not evaluate, and does once they have.
	waits bool
	// vars are the owner's number variables, for a rule whose criteria
	// read any (#3255).
	vars map[string]float64
}

// windowBucketSamples is the most samples one bucket of a window averages:
// its newest. A window reads at most MaxWindowPoints of them per series,
// so its cost is bounded whatever the key's cadence.
const windowBucketSamples = 4

// ruleWindowSQL reads one component's series of a metric key over a window,
// observed and calculated (a command's intended row is not an observation),
// as MaxWindowPoints even buckets of the window's WindowBucket, newest
// first. Each bucket probes each series through its (series_id, ts) index
// for its newest windowBucketSamples rows and averages them, so a read
// touches at most buckets x samples rows a series: the bound is in the
// probe, not a limit applied after the rows are grouped. An empty bucket
// is no point.
var ruleWindowSQL = `with s as materialized (
		select s.id from metric_series s
		join metric_type_in_effect() t on t.id = s.metric_type_id
		where s.owner_id = $1::uuid and s.owner_kind = 'component' and t.name = $2 and s.instance = $3
			and s.provenance in ('observed', 'calculated'))
	select w.at, w.value, w.waits from (select b.i, avg(extract(epoch from p.ts))::float8 as at, avg(p.value)::float8 as value, false as waits
	from generate_series(1, $5::int) b(i)
	cross join lateral (
		select f.ts, f.value from s cross join lateral (
			select m.ts, m.value from metric m
			where m.series_id = s.id
				and m.ts > now() - make_interval(secs => b.i * $4::float8)
				and m.ts <= now() - make_interval(secs => (b.i - 1) * $4::float8)
			order by m.ts desc limit $6) f
		order by f.ts desc limit $6) p
	group by b.i
	union all select 0, 0, 0, true where ` + waitsSQL("$1::uuid") + `) w
	order by w.i`

// ruleAgeSQL is how long one component's series of a key has run: since its
// oldest sample still kept, observed or calculated, read through each
// series' index; 0 for a series with none.
var ruleAgeSQL = `select coalesce(greatest(extract(epoch from now() - min(f.ts)), 0), 0)::float8, ` + waitsSQL("$1::uuid") + ` from metric_series s
	join metric_type_in_effect() t on t.id = s.metric_type_id
	cross join lateral (select m.ts from metric m where m.series_id = s.id order by m.ts limit 1) f
	where s.owner_id = $1::uuid and s.owner_kind = 'component' and t.name = $2 and s.instance = $3
		and s.provenance in ('observed', 'calculated')`

// processAgeSQL is how long the process reporting on one component has run:
// its newest process-uptime, plus the time since that sample; 0 for a
// component with none.
var processAgeSQL = `select coalesce((select greatest(extract(epoch from now() - f.ts) + f.value, 0) from metric_series s
	join metric_type_in_effect() t on t.id = s.metric_type_id
	cross join lateral (select m.ts, m.value from metric m where m.series_id = s.id order by m.ts desc limit 1) f
	where s.owner_id = $1::uuid and s.owner_kind = 'component' and t.name = $2 and s.instance = ''
		and s.provenance = 'observed'
	order by f.ts desc limit 1), 0)::float8, ` + waitsSQL("$1::uuid")

// ruleHistory reads what a rule's criteria read of one series beyond its
// newest sample: its window over the rule's sample_window, oldest first, and
// its age. Nothing, with no query, for a rule whose criteria read neither,
// or one whose criteria do not compile (decide reports it).
func (p *PG) ruleHistory(ctx context.Context, tx pgx.Tx, r EventRule, o *ruleOwner, instance string) (ruleHistory, error) {
	var h ruleHistory
	j, err := p.judges.judge(r)
	if err != nil {
		return h, nil
	}
	if j.ReadsVariables() {
		if h.vars, err = o.variables(ctx, tx); err != nil {
			return h, err
		}
	}
	if r.SampleLane != rules.LaneMetric {
		return h, nil
	}
	componentID := o.comp.ID
	if r.SampleWindow > 0 && j.ReadsWindow() {
		if h.window, h.waits, err = ruleWindow(ctx, tx, r, componentID, instance); err != nil {
			return h, err
		}
	}
	if j.ReadsAge() && !h.waits {
		if h.age, h.waits, err = ruleAge(ctx, tx, r.SampleKey, componentID, instance); err != nil {
			return h, fmt.Errorf("storage: rule %s age on %s: %w", r.Name, componentID, err)
		}
	}
	return h, nil
}

// ruleWindow is a rule's window on one series, oldest first, and whether the
// component's values are still changing hands (waitsSQL).
func ruleWindow(ctx context.Context, tx pgx.Tx, r EventRule, componentID, instance string) (pts []rules.Point, waits bool, err error) {
	bucket := max(rules.WindowBucket(r.SampleWindow).Seconds(), 1e-6)
	rows, err := tx.Query(ctx, ruleWindowSQL, componentID, r.SampleKey, instance, bucket, rules.MaxWindowPoints, windowBucketSamples)
	if err != nil {
		return nil, false, fmt.Errorf("storage: rule %s window on %s: %w", r.Name, componentID, err)
	}
	pts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (rules.Point, error) {
		var pt rules.Point
		var w bool
		err := row.Scan(&pt.At, &pt.Value, &w)
		waits = waits || w
		return pt, err
	})
	if err != nil {
		return nil, false, fmt.Errorf("storage: rule %s window on %s: %w", r.Name, componentID, err)
	}
	slices.Reverse(pts)
	return pts, waits, nil
}

// ruleAge is how long a series has run, in seconds, and waits as ruleWindow's. A process's own key
// restarts with the process, so its age runs from the process's start (its
// process-uptime on the same component), not from a series that spans
// restarts; any other key's runs from its oldest kept sample.
func ruleAge(ctx context.Context, tx pgx.Tx, key, componentID, instance string) (age float64, waits bool, err error) {
	if writerclass.ProcessSelf(key) {
		err = tx.QueryRow(ctx, processAgeSQL, componentID, writerclass.ProcessUptime).Scan(&age, &waits)
	} else {
		err = tx.QueryRow(ctx, ruleAgeSQL, componentID, key, instance).Scan(&age, &waits)
	}
	return age, waits, err
}
