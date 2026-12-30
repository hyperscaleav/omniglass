package storage

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/tail"
)

// observedEvery is how long a series' stamp stands before a batch that
// observes the series again rewrites it (#3091): a series a poll reads
// faster than this is stamped at most once in the window, the coalescing
// endpoint_live's stamp has (liveStampEvery), so observed_at may lag a
// value's latest sighting by up to this much.
const observedEvery = liveStampEvery

// seriesObserver is the observer a property series' stamp names
// (property_observed.observer): the row's source, or for a fanned row its
// managing component's uuid and endpoint, the endpoint being the source's last segment
// (sourceKeySQL's), so a managing component renamed between two batches keeps one
// stamp. observerStampSQL is its SQL twin. Pure.
func seriesObserver(source, managedBy string) string {
	if managedBy == "" {
		return source
	}
	return managedBy + "/" + source[strings.LastIndex(source, "/")+1:]
}

// observerStampSQL is seriesObserver over a stored row's source and
// upstream_component_id SQL expressions, what a read joins a row's stamp on.
func observerStampSQL(source, managedBy string) string {
	return fmt.Sprintf(`(case when %[2]s is null then %[1]s else %[2]s::text || '/' || regexp_replace(%[1]s, '^.*/', '') end)`, source, managedBy)
}

// observedStampSQL is the stamp of the series of the property row aliased
// alias, owned by the arc expression arc: when its value was last observed,
// NULL when no batch has stamped it.
func observedStampSQL(alias, arc string) string {
	return observedLookupSQL(arc, alias+".property_type_id", alias+".instance", alias+".provenance", alias+".source", alias+".upstream_component_id")
}

// observedLookupSQL is the one read of a series' stamp, every reader's
// (observedStampSQL, latestObservedPerInstanceSQL), over SQL expressions naming
// the series. A move of the stamp out of Postgres changes it, stampObserved
// (the write), the table-instance retention prunes in table_instances.go, and
// the owner and property type cascades the table's foreign keys carry (#3091).
func observedLookupSQL(owner, typeID, instance, provenance, source, managedBy string) string {
	return fmt.Sprintf(`(select o.observed_at from property_observed o
			where o.owner_id = %s and o.property_type_id = %s and o.instance = %s
			  and o.provenance = %s and o.observer = %s)`, owner, typeID, instance, provenance, observerStampSQL(source, managedBy))
}

// observedSeries is one series a batch observed, at the latest time the batch
// carries for it.
type observedSeries struct {
	kind, arc, key, instance, observer string
	at                                 time.Time
}

// observedSeriesOf folds a batch's rows into the series they observe, each
// once at its latest time, in a fixed order. A series is the transition
// guard's (propertySeriesKey), so the lock of each is held when this runs.
// Pure.
func observedSeriesOf(evs []PropertySampleWrite, arcs []string, stamps []time.Time, managedBy string) []observedSeries {
	type id struct{ kind, arc, key, instance, observer string }
	at := make(map[id]time.Time, len(evs))
	for i, ev := range evs {
		k := id{ev.OwnerKind, arcs[i], ev.Key, ev.Instance, seriesObserver(ev.Source, managedBy)}
		if t, ok := at[k]; !ok || stamps[i].After(t) {
			at[k] = stamps[i]
		}
	}
	out := make([]observedSeries, 0, len(at))
	for k, t := range at {
		out = append(out, observedSeries{k.kind, k.arc, k.key, k.instance, k.observer, t})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.arc != b.arc {
			return a.arc < b.arc
		}
		if a.key != b.key {
			return a.key < b.key
		}
		if a.instance != b.instance {
			return a.instance < b.instance
		}
		return a.observer < b.observer
	})
	return out
}

// stampObserved records that a batch observed each series it carries,
// changed or not (#3091): one multi-row upsert, in the batch's transaction and
// under the series locks the transition guard holds. A series stamped within
// observedEvery of this observation, or later, is left as it is, so a series
// costs at most one row write per window however often it is read.
//
// It returns the components and systems whose stamp it wrote, what a live page
// is told was checked again (#4433).
func stampObserved(ctx context.Context, tx pgx.Tx, series []observedSeries, provenance string) ([]ObservedOwner, error) {
	if len(series) == 0 {
		return nil, nil
	}
	kinds := make([]string, len(series))
	arcs := make([]string, len(series))
	keys := make([]string, len(series))
	instances := make([]string, len(series))
	observers := make([]string, len(series))
	ats := make([]time.Time, len(series))
	for i, s := range series {
		kinds[i], arcs[i], keys[i], instances[i], observers[i], ats[i] = s.kind, s.arc, s.key, s.instance, s.observer, s.at
	}
	rows, err := tx.Query(ctx, `insert into property_observed
			(component_id, system_id, location_id, outpost_id, record_id, property_type_id, instance, provenance, observer, observed_at)
		select case when u.kind = 'component' then u.arc::uuid end, case when u.kind = 'system' then u.arc::uuid end,
			case when u.kind = 'location' then u.arc::uuid end, case when u.kind = 'outpost' then u.arc::uuid end,
			case when u.kind = 'record' then u.arc::uuid end,
			pt.id, u.instance, $7::text, u.observer, u.at
		from unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[])
			with ordinality as u(kind, arc, key, instance, observer, at, ord)
		join property_type_in_effect() pt on pt.name = u.key
		order by u.ord
		on conflict (owner_id, property_type_id, instance, provenance, observer) do update set observed_at = excluded.observed_at
		where property_observed.observed_at < excluded.observed_at - $8::interval
		returning case when component_id is not null then 'component' when system_id is not null then 'system' else '' end,
			coalesce(component_id, system_id)::text`,
		kinds, arcs, keys, instances, observers, ats, provenance, observedEvery)
	if err != nil {
		return nil, fmt.Errorf("storage: stamp observed properties: %w", err)
	}
	seen := map[ObservedOwner]bool{}
	var out []ObservedOwner
	var kind string
	var id *string
	if _, err := pgx.ForEachRow(rows, []any{&kind, &id}, func() error {
		if id == nil {
			return nil
		}
		if o := (ObservedOwner{Kind: kind, ID: *id}); !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: stamp observed properties: %w", err)
	}
	return out, nil
}

// ObservedOwner is a component or a system whose values a batch read again.
type ObservedOwner struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// RelayObserved hands the owners each committed batch read again to relay in
// place of this server's own tail, so a server cluster can carry them to the
// server a page is connected to (#4433). The bus sets it; relay delivers with
// PublishObserved, here too.
func (p *PG) RelayObserved(relay func([]ObservedOwner)) { p.observedRelay.Store(&relay) }

// PublishObserved tells this server's live pages that the owners' values were
// read again. Only owners a page follows land on the tail.
func (p *PG) PublishObserved(owners []ObservedOwner) {
	rows := make([]tail.Row, len(owners))
	for i, o := range owners {
		rows[i] = tail.Row{Lane: tail.LaneChange, OwnerKind: o.Kind, OwnerID: o.ID, Key: tail.ChangeObserved}
	}
	p.tail.PublishObserved(rows)
}

func (p *PG) observedCommitted(owners []ObservedOwner) {
	if relay := p.observedRelay.Load(); relay != nil {
		(*relay)(owners)
		return
	}
	p.PublishObserved(owners)
}

// observedSince is when a series row was last observed, given its stamp and
// its own ts: the later of the two, since a change lands its row at once while
// its stamp may stand coalesced up to observedEvery behind. nil, with no
// stamp, stays nil: a row no batch stamped was never observed by the ingest.
// Pure.
func observedSince(stamp *time.Time, ts time.Time) *time.Time {
	if stamp == nil {
		return nil
	}
	if ts.After(*stamp) {
		return &ts
	}
	return stamp
}
