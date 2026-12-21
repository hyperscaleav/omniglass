package storage

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
//
// A row a component reads through a relationship to a service's record
// (#3820: no instance, come through the service) is stamped where the service
// keeps it: on the service, under the record, by its endpoint.
func observedLookupSQL(owner, typeID, instance, provenance, source, managedBy string) string {
	return fmt.Sprintf(`coalesce((select o.observed_at from property_observed o
			where o.owner_id = %[1]s and o.property_type_id = %[2]s and o.instance = %[3]s
			  and o.provenance = %[4]s and o.observer = %[5]s),
		(select o.observed_at from `+recordLinksSQL("%[1]s", false)+` l
			join property_observed o on o.owner_id = l.service and o.property_type_id = %[2]s and o.instance = l.record
			  and o.provenance = %[4]s and o.observer = regexp_replace(%[6]s, '^.*/', '')
			where %[3]s = '' and l.service = %[7]s))`, owner, typeID, instance, provenance, observerStampSQL(source, managedBy), source, managedBy)
}

// observedSeries is one series a batch observed, at the latest time the batch
// carries for it.
type observedSeries struct {
	kind, arc, key, instance, observer string
	at                                 time.Time
}

// observedSeriesOf folds a batch's rows into the series they observe, each
// once at its latest time, in a fixed order. A series is the transition
// guard's (propertySeriesLockKey), so every one is locked when this runs.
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
func stampObserved(ctx context.Context, tx pgx.Tx, series []observedSeries, provenance string) error {
	if len(series) == 0 {
		return nil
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
	if _, err := tx.Exec(ctx, `insert into property_observed
			(component_id, system_id, location_id, outpost_id, property_type_id, instance, provenance, observer, observed_at)
		select case when u.kind = 'component' then u.arc::uuid end, case when u.kind = 'system' then u.arc::uuid end,
			case when u.kind = 'location' then u.arc::uuid end, case when u.kind = 'outpost' then u.arc::uuid end,
			pt.id, u.instance, $7::text, u.observer, u.at
		from unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[])
			with ordinality as u(kind, arc, key, instance, observer, at, ord)
		join property_type_in_effect() pt on pt.name = u.key
		order by u.ord
		on conflict (owner_id, property_type_id, instance, provenance, observer) do update set observed_at = excluded.observed_at
		where property_observed.observed_at < excluded.observed_at - $8::interval`,
		kinds, arcs, keys, instances, observers, ats, provenance, observedEvery); err != nil {
		return fmt.Errorf("storage: stamp observed properties: %w", err)
	}
	return nil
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
