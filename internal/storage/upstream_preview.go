package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A preview of a rule that reads a value through a relationship (#3634) follows
// that value's own history beside the series it evaluates: the rule is evaluated
// at each sample of either, as it is live. The relationships are today's.
//
// What such a preview answers about a component tells what its upstream
// reported, so a component whose upstream the caller may not read is left out,
// as one whose variables the caller may not read is.

// upstreamEnd is the upstream of a component's only live relationship of a type,
// the instance it is on, and whether the preview's caller may read it.
type upstreamEnd struct {
	component, instance string
	readable            bool
}

// upstreamEnds is each component's upstreamEnd by relationship type.
type upstreamEnds map[string]map[string]upstreamEnd

func previewUpstreamEnds(ctx context.Context, q querier, comps []string, visible scope.Set) (upstreamEnds, error) {
	f := newReadFilter(componentTable, visible, 2)
	rows, err := q.Query(ctx, f.With+` select l.downstream::text, l.type, l.upstream::text, l.instance, (`+f.Pred("l.upstream")+`)
		from (`+onlyUpstreamSQL()+`) l`, append([]any{comps}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule preview upstreams: %w", err)
	}
	defer rows.Close()
	out := upstreamEnds{}
	for rows.Next() {
		var comp, typ string
		var e upstreamEnd
		if err := rows.Scan(&comp, &typ, &e.component, &e.instance, &e.readable); err != nil {
			return nil, fmt.Errorf("storage: rule preview upstreams: %w", err)
		}
		if out[comp] == nil {
			out[comp] = map[string]upstreamEnd{}
		}
		out[comp][typ] = e
	}
	return out, rows.Err()
}

// hides reports whether evaluating reads on comp would show the caller a value
// of a component they may not read.
func (u upstreamEnds) hides(comp string, reads []rules.UpstreamKey) bool {
	return slices.ContainsFunc(reads, func(k rules.UpstreamKey) bool {
		e, ok := u[comp][k.Type]
		return ok && !e.readable
	})
}

// related is the types comp has exactly one live relationship of.
func (u upstreamEnds) related(comp string) []string { return slices.Sorted(maps.Keys(u[comp])) }

// previewSeries reads one series for a preview, in time order: the samples in
// the window the ingest would have evaluated, and before them the newest few. At
// most limit window samples are read, and read is how many; more says there are
// others. A reading over the metric lane looks back RulePreviewSeedLookback for
// the samples before the window, and so does one over the property lane unless
// the rule reads an upstream (through): a property is written only when it
// changes, so its value now may be older than any lookback. An upstream's series
// is read as the rule reads it live: its readings alone, not a value an operator
// declared or a command intended.
func previewSeries(ctx context.Context, tx pgx.Tx, lane rules.Lane, days, comp, typeID, instance string, since time.Time, limit int, through, upstream bool) (out []previewSample, read int, more bool, err error) {
	where := ""
	if upstream {
		where = "s.provenance in ('observed', 'calculated')" // the metric lane reads no other
	}
	window, err := previewProbe(ctx, tx, previewWindowWhereSQL(lane, days, where), comp, typeID, instance, since, limit+1)
	if err != nil || len(window) > limit {
		return nil, 0, err == nil, err
	}
	from := since.Add(-RulePreviewSeedLookback)
	if through && lane == rules.LaneProperty {
		from = time.Unix(0, 0)
	}
	seeds, err := previewProbe(ctx, tx, previewSeedWhereSQL(lane, days, where), comp, typeID, instance, since, from, RulePreviewSeedProbe)
	if err != nil {
		return nil, 0, false, err
	}
	slices.Reverse(seeds) // newest first as read
	return append(seeds, judgedInArrival(window)...), len(window), false, nil
}

// previewStep is one moment a preview evaluates a series at: the series' value
// then, and the values the rule reads through relationships then.
type previewStep struct {
	ts       time.Time
	value    any
	upstream rules.UpstreamValues
}

// previewSteps is the moments to evaluate a series at, in time order: each of
// its own samples, and each new value of an upstream once it has one of its own.
// own and each of ups are in time order. An upstream's new value at the moment
// of another sample is evaluated with it.
func previewSteps(own []previewSample, ups map[rules.UpstreamKey][]previewSample, related []string) []previewStep {
	now := previewStep{upstream: rules.UpstreamValues{Related: related}}
	var out []previewStep
	ups = maps.Clone(ups)
	next := func() (rules.UpstreamKey, bool) {
		var first rules.UpstreamKey
		found := false
		for k, s := range ups {
			if len(s) > 0 && (!found || s[0].ts.Before(ups[first][0].ts)) {
				first, found = k, true
			}
		}
		return first, found
	}
	started := false
	for {
		k, moved := next()
		if moved && (len(own) == 0 || !ups[k][0].ts.After(own[0].ts)) {
			s := ups[k][0]
			ups[k] = ups[k][1:]
			values := maps.Clone(now.upstream.Values)
			if values == nil {
				values = map[rules.UpstreamKey]any{}
			}
			values[k] = s.value
			now.upstream.Values, now.ts = values, s.ts
			after, another := next()
			if !started || (len(own) > 0 && own[0].ts.Equal(s.ts)) || (another && ups[after][0].ts.Equal(s.ts)) {
				continue
			}
		} else if len(own) > 0 {
			now.ts, now.value, started = own[0].ts, own[0].value, true
			own = own[1:]
		} else {
			return out
		}
		out = append(out, now)
	}
}
