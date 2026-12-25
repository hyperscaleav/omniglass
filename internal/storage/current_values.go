package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
)

// CurrentValue is the current value of one series: its latest row per (type,
// owner arc, instance, provenance), read from the series itself (#591 retired
// the maintained cache). Value is the row's jsonb form, TS the value's own
// time (the sample time for observed, the effect time for intended), and
// Instance and Source the series it was read from (ADR-2877: which value of
// the key it is, and for an observed row who observed it, a fanned row's
// managing component by its current name).
type CurrentValue struct {
	Value      json.RawMessage
	TS         time.Time
	Provenance string
	Instance   string
	Source     string
	// ObservedAt is when the value's series last observed it (#3091),
	// changed or not; nil on a read that does not carry it, and on a series
	// no batch has stamped.
	ObservedAt *time.Time
	// managedBy is the component a fanned value came through (its
	// upstream_component_id), read on the observed reads only: empty for one the
	// owner's own endpoint or a push wrote.
	managedBy string
}

// PropertyReconciliation is one property's want/told/is pivot for an owner, the
// block a row of the owner's properties read carries (#1297): the declared
// value (want, resolved live from the cascade, nil when nothing declares the
// key), the intended value (told, nil until a command writes one), and the
// observed value (is). All three are series reads, and an owner-level question
// (ADR-0456): want is the owner's declaration, told the newest intended value on
// any instance, and is resolved across every live observed instance worst-case,
// IsInstance and IsSource naming the instance it came from and its observer
// (two observers of one instance are two perspectives, ADR-2877). Drift is config-drift: some
// observed instance differs from want, so it is false when nothing is declared.
// The windowed form (is vs told within a settle window) is command settlement.
type PropertyReconciliation struct {
	Want       json.RawMessage
	Told       json.RawMessage
	Is         json.RawMessage
	IsInstance string
	IsSource   string
	// IsObservedAt is when is was last observed (#3091): its series' stamp,
	// which advances on every batch that delivers the value while the value
	// stands still. Nil when nothing has stamped the series.
	IsObservedAt *time.Time
	Drift        bool
	// Observers lists every live observer's latest of every live instance,
	// newest first, only when some instance has more than one (ADR-2877): Is
	// is their worst case, and the list is what each one saw.
	Observers []ObserverSample
	// IsOrigin is where the observed value (is) came from (#2864): the
	// driver poll or listener and the managing component that read it; the zero Origin
	// when nothing observes the key.
	IsOrigin valueorigin.Origin
	// Whole is what the owner reports for the key as one thing (#4039), nil when
	// nothing does or only its parts do (a MAC address per port). Is resolves
	// across every instance, so it may be a part's.
	Whole *WholeReading
}

// WholeReading is one key's observed value for its owner as a whole.
type WholeReading struct {
	Value json.RawMessage
	// Drift is whether it differs from what is declared.
	Drift  bool
	Origin valueorigin.Origin

	source, instance string
}

// wholeReading picks it from the live observed values (newest first): the ones
// that name no instance, else those of the only instance there is, resolved
// against want as is is (worstCaseValue). A value the owner reports itself is
// its own, whoever else read the same one since. Pure.
func wholeReading(want json.RawMessage, observed []CurrentValue) *WholeReading {
	instances := map[string][]CurrentValue{}
	for _, v := range observed {
		instances[v.Instance] = append(instances[v.Instance], v)
	}
	values, ok := instances[""]
	if !ok {
		if len(instances) != 1 {
			return nil
		}
		values = instances[observed[0].Instance]
	}
	is, drift := worstCaseValue(want, values)
	if is.managedBy != "" {
		for i := range values {
			if values[i].managedBy == "" && sameValue(values[i].Value, is.Value) {
				is = &values[i]
				break
			}
		}
	}
	return &WholeReading{Value: is.Value, Drift: drift, source: is.Source, instance: is.Instance}
}

// reconcileProperties folds the reconciliation into the declared resolution
// (#1297). Each declared row (the set value, else the contract default) gains
// its pivot; a row a calc rule writes that nothing declares gains none, since a
// calculated value is not what anyone asked for. Then every key the owner has a
// live observation of or a command targeted, but nothing declares or
// calculates, joins as a row of its own with want nil: an observed-only key is
// a property the owner has. A key whose only observer is retired, and that no
// command told, has no live value and no row. arc is the owner's resolved arc,
// already scope-checked by the caller. Rows return ordered by key.
func (p *PG) reconcileProperties(ctx context.Context, q querier, ownerKind, arc string, effs []EffectiveProperty) ([]EffectiveProperty, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(effs))
	for i := range effs {
		e := &effs[i]
		have[e.PropertyTypeName] = true
		if e.SourceRuleID != "" && !e.FromContract {
			continue
		}
		want := e.SetValue
		if want == nil {
			want = e.DefaultValue
		}
		if e.Reconciliation, err = p.reconcileKey(ctx, q, ownerKind, col, arc, e.PropertyTypeName, want); err != nil {
			return nil, err
		}
	}
	extra, err := p.seriesKeys(ctx, q, ownerKind, col, arc)
	if err != nil {
		return nil, err
	}
	for _, e := range extra {
		if have[e.PropertyTypeName] {
			continue
		}
		rec, err := p.reconcileKey(ctx, q, ownerKind, col, arc, e.PropertyTypeName, nil)
		if err != nil {
			return nil, err
		}
		if rec.Is == nil && rec.Told == nil {
			continue
		}
		e.Reconciliation = rec
		effs = append(effs, e)
	}
	sort.SliceStable(effs, func(i, j int) bool { return effs[i].PropertyTypeName < effs[j].PropertyTypeName })
	return effs, nil
}

// reconcileKey pivots one key against want: told is the newest intended value on
// any instance a command named, is the worst case over the live observed
// instances (worstCaseValue). arc is a resolved, scope-checked arc, so the
// series reads bind it directly rather than re-resolving the owner per key.
func (p *PG) reconcileKey(ctx context.Context, q querier, ownerKind, col, arc, key string, want json.RawMessage) (*PropertyReconciliation, error) {
	observed, err := readPropertyValues(ctx, q, arc, key, observedPropertySQL(col), ownerKind, arc, key, transportNames(), nativeKeys())
	if err != nil {
		return nil, err
	}
	intended, err := readPropertyValues(ctx, q, arc, key, latestIntendedSQL(col), ownerKind, arc, key)
	if err != nil {
		return nil, err
	}
	rec := &PropertyReconciliation{Want: want}
	is, drift := worstCaseValue(want, observed)
	if is != nil {
		rec.Is, rec.IsInstance, rec.IsSource, rec.IsObservedAt = is.Value, is.Instance, is.Source, is.ObservedAt
	}
	if len(intended) > 0 {
		rec.Told = intended[0].Value
	}
	rec.Drift = drift
	rec.Whole = wholeReading(want, observed)
	if rec.Observers, err = p.observerSamples(ctx, q, ownerKind, arc, observed); err != nil {
		return nil, err
	}
	return rec, nil
}

// observerSamples is the per-observer list of a key's live observed values
// (newest first, as read), nil unless some instance has more than one
// observer: a key with one observer per instance reads as its instances.
// Endpoint marks a source naming one of the owner's own endpoints, read only
// when the list is.
func (p *PG) observerSamples(ctx context.Context, q querier, ownerKind, arc string, observed []CurrentValue) ([]ObserverSample, error) {
	if !severalObservers(observed) {
		return nil, nil
	}
	own := map[string]bool{}
	if ownerKind == "component" {
		rows, err := q.Query(ctx, `select name from endpoint where component = $1`, arc)
		if err != nil {
			return nil, fmt.Errorf("storage: owner endpoints %s: %w", arc, err)
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, fmt.Errorf("storage: owner endpoints %s: %w", arc, err)
		}
		for _, n := range names {
			own[n] = true
		}
	}
	out := make([]ObserverSample, len(observed))
	for i, v := range observed {
		out[i] = ObserverSample{Instance: v.Instance, Source: v.Source, Value: v.Value, TS: v.TS, Endpoint: own[v.Source]}
	}
	return out, nil
}

// severalObservers is whether some instance among values has more than one
// observer. Pure.
func severalObservers(values []CurrentValue) bool {
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if seen[v.Instance] {
			return true
		}
		seen[v.Instance] = true
	}
	return false
}

// seriesKeysSQL lists the catalog rows of every property key an owner arc ($1
// owner kind, $2 arc) has an observed row of or a command targeted: the keys
// beyond the declared cascade that the properties read can carry. The reserved
// family ($3, writerclass.ReservedNames: a native probe key, health, a command
// lifecycle key) is left out: a probe key is the outpost's verdict on an
// endpoint, whose own surface is the reachability read (which withholds a
// gated rung's frozen fact), and health is the rollup's, not a property an
// operator could ask for. One probe per catalog key, each an index prefix
// (the component series index leads with component and type; the system and
// location owner indexes with type and owner; the command owner indexes with
// the arc), stopping at the first row. Whether the observation is live, and
// whether the command left an intended value, is the per-key reconcileKey's to
// judge.
func seriesKeysSQL(col string) string {
	return fmt.Sprintf(`select pt.name, pt.id::text, pt.label, pt.data_type from property_type pt
		where (exists (select 1 from property s
				where s.owner_kind = $1 and s.%[1]s = $2 and s.property_type_id = pt.id and s.provenance = 'observed')
		   or exists (select 1 from command c join command_type ct on ct.id = c.command_type_id
				where c.owner_kind = $1 and c.%[1]s = $2 and ct.target_property_type_id = pt.id))
		  and not (pt.name = any($3::text[]))
		order by pt.name`, col)
}

// seriesKeys reads seriesKeysSQL into catalog-only rows: no contract, no
// declared value, nothing set.
func (p *PG) seriesKeys(ctx context.Context, q querier, ownerKind, col, arc string) ([]EffectiveProperty, error) {
	rows, err := q.Query(ctx, seriesKeysSQL(col), ownerKind, arc, writerclass.ReservedNames())
	if err != nil {
		return nil, fmt.Errorf("storage: series keys %s/%s: %w", ownerKind, arc, err)
	}
	defer rows.Close()
	var out []EffectiveProperty
	for rows.Next() {
		var (
			e     EffectiveProperty
			label *string
		)
		if err := rows.Scan(&e.PropertyTypeName, &e.PropertyTypeID, &label, &e.DataType); err != nil {
			return nil, fmt.Errorf("storage: scan series key: %w", err)
		}
		if label != nil {
			e.Label = *label
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestValue reads the current value of one series: its latest row by (type,
// owner, instance, provenance). Scope-guarded like EffectiveProperties: an
// out-of-scope owner is that kind's non-disclosing not-found. A series with no
// rows (or whose current declared row is the unset tombstone) returns nil, nil.
func (p *PG) LatestValue(ctx context.Context, ownerKind, ownerID, key, instance, provenance string, read scope.Set) (*CurrentValue, error) {
	oc, ok := ownerContracts[ownerKind]
	if !ok {
		return nil, ErrUnknownOwnerKind
	}
	inScope, err := p.ownerInScope(ctx, p.pool, ownerKind, ownerID, read)
	if err != nil {
		return nil, err
	}
	if !inScope {
		return nil, oc.notFound
	}
	return p.latestValue(ctx, p.pool, ownerKind, ownerID, key, instance, "", provenance, read)
}

// latestValue is the unguarded series lookup, so a caller that has already
// scope-checked the owner (command settlement) can
// read many provenances without re-checking each time. The series order is
// seriesOrderSQL's: a declared or intended series orders by insertion (id
// desc), every other by the value's own time with the row id breaking
// same-instant ties.
//
// The two orders are split by who supplies `ts` (#712). The observed lane
// accepts a caller-supplied timestamp (an outpost backfilling, a device reporting
// a reading it took a minute ago), so `ts` LEADS there and a late-arriving
// older sample must not become current merely by being written last. The cost
// of that ordering is that a database clock stepping backwards between two
// writes to one series resolves to the earlier-written row, which no tiebreak
// can reach, because there is no tie. A declared row never carries a caller's
// timestamp (SetProperty and ClearProperty insert with `ts` defaulted), nor does
// an intended one (IssueCommand does the same), so their `ts` is only an annotation and the identity id is the authoritative order:
// the backwards step cannot reach it. `property.id` is a bigint identity
// column, so `id desc` is the sequence descending, not an arbitrary identifier
// (the first reading of #712 took it for a random uuid and filed a
// nondeterminism that does not exist; series_order_test.go asserts the
// column's shape out of the live catalog so a change to it fails loudly rather
// than quietly making that reading true).
//
// ownerID is resolved once here, via ownerArcValueInScope (uuid-or-name,
// ADR-0062; ambiguity judged within s, ruling 2, #627): LatestValue
// already scope-checked the owner via ownerInScope before reaching it (and
// settlement reads an already-resolved arc), but
// re-resolving the same bare name a second time SCOPE-BLIND would still leak
// an out-of-scope row's uuid on a name unique to the caller's own scope but
// ambiguous fleet-wide, which is exactly what calling the scope-blind
// ownerArcValue here used to do even after the first check passed. An
// unknown (or entirely out-of-scope) owner folds to nil, no error, matching
// the old inline subquery's silent no-match; a future caller that has not
// already scope-checked the owner must not start hard-erroring on a check
// this function never used to perform.
func (p *PG) latestValue(ctx context.Context, q querier, ownerKind, ownerID, key, instance, source, provenance string, s scope.Set) (*CurrentValue, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValueInScope(ctx, q, ownerKind, ownerID, s)
	if isOwnerNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	// An observed value reads typed, as a declared one is (observedValueExpr).
	valueExpr := declaredCurrentExpr
	if provenance == "observed" {
		valueExpr = observedValueExpr("value", keyDataTypeSQL)
	}
	sql := fmt.Sprintf(`select `+valueExpr+`, ts, provenance from property
		where owner_kind = $1 and %s = $2
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
		  and instance = $4 and provenance = $5 and ($6 = '' or source = $6)
		order by `+seriesOrderSQL(provenance)+`
		limit 1`, col)
	var (
		cv    CurrentValue
		value []byte
	)
	err = q.QueryRow(ctx, sql, ownerKind, arc, key, instance, provenance, source).Scan(&value, &cv.TS, &cv.Provenance)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: latest value %s/%s[%s]: %w", ownerID, key, instance, err)
	}
	if value == nil {
		// The latest declared row is the unset tombstone: no current value.
		return nil, nil
	}
	cv.Value = copyRaw(value)
	cv.Instance = instance
	return &cv, nil
}

// seriesOrderSQL is the `order by` list that puts a property series' current
// row first, by the lane that wrote it (#712). The declared and intended lanes
// order by insertion, `id desc`: their rows never carry a caller's timestamp
// (a declared row is an operator's write, an intended row a command's, both
// stamped by the database), so the identity id is the authoritative sequence
// and a wall clock stepping backwards between two writes cannot make the
// earlier row win. Every other provenance keeps `ts desc, id desc`, because the
// observed and calculated lanes accept a caller-supplied `ts` and a
// late-arriving older sample must not become current merely by being written
// last. A query whose provenance is a fixed declared or intended literal
// writes `id desc` itself and names this rule beside it.
func seriesOrderSQL(provenance string) string {
	if insertionOrdered(provenance) {
		return "id desc"
	}
	return "ts desc, id desc"
}

// insertionOrdered reports whether a provenance's series is ordered by
// insertion rather than by `ts`: the lanes whose `ts` the database stamps.
func insertionOrdered(provenance string) bool {
	return provenance == declaredProvenance || provenance == "intended"
}
