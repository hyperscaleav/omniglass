package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// A value a service reports about a record names both ends: its source, the
// service (upstream_component_id) and the record it named (record_id), and its
// subject, the component or system the record is linked to. With no link the
// subject is empty: the row's owner is the record (owner_kind 'record'), which
// no rule evaluates and no component's page reads.

// ownerRecord is the owner kind of a value with no subject.
const ownerRecord = "record"

// RecordRef is the record a value was reported about: its key and value, its
// row's id, empty until the landing makes the row, and how many times what the
// match proposes for it had changed (service_record.proposal).
type RecordRef struct {
	IdentityKey
	ID       string
	Proposal int
	// Aging is a record last marked heard more than a day ago.
	Aging bool
	// Sent is a record already marked as having sent a value
	// (service_record.sent_value). A landing marks one that is not.
	Sent bool
}

func (r *RecordRef) id() string {
	if r == nil {
		return ""
	}
	return r.ID
}

// of is what a metric series of an owner of this kind keeps of the record: its
// id, and for a record with no subject the proposal it is under.
func (r *RecordRef) of(ownerKind string) (string, int32) {
	if r == nil {
		return "", 0
	}
	if ownerKind != ownerRecord {
		return r.ID, 0
	}
	return r.ID, int32(r.Proposal)
}

// recordServiceLock is the lock that orders a service's landings, which hold
// it shared, and the writes that place its records, which hold it alone: a
// value resolved to no subject lands before a link's commit, where the link
// finds it, or is resolved again.
func recordServiceLock(service string) string { return "record-service/" + service }

// placeRecords gives every fanned value of the batch its record's row, making
// the row of a record heard for the first time, one statement however many
// there are. It takes each service's lock first (recordServiceLock),
// unless they are held: the batch's receipt took them. The
// caller's rows are left as they were: a group whose records had no row yet
// gets a copy.
func placeRecords(ctx context.Context, bt *batchTx, groups []landGroup, held bool) error {
	type key struct {
		service string
		IdentityKey
	}
	ids := map[key]string{}
	var services, on, keys, values, mark []string
	seen := map[string]bool{}
	each := func(f *FannedRows, fn func(kind *string, owner *string, r **RecordRef)) {
		for i := range f.Metrics {
			fn(&f.Metrics[i].OwnerKind, &f.Metrics[i].OwnerID, &f.Metrics[i].Record)
		}
		for i := range f.Properties {
			fn(&f.Properties[i].OwnerKind, &f.Properties[i].OwnerID, &f.Properties[i].Record)
		}
		for i := range f.Events {
			fn(&f.Events[i].OwnerKind, &f.Events[i].OwnerID, &f.Events[i].Record)
		}
		for i := range f.LogLines {
			fn(&f.LogLines[i].OwnerKind, &f.LogLines[i].OwnerID, &f.LogLines[i].Record)
		}
	}
	var missing []int
	for gi := range groups {
		f := groups[gi].Fanned
		if f == nil {
			continue
		}
		service := f.Writer.Component
		if !slices.Contains(services, service) {
			services = append(services, service)
		}
		short := false
		each(f, func(kind, _ *string, r **RecordRef) {
			ref := *r
			if ref == nil {
				return
			}
			if ref.ID != "" {
				if !seen[ref.ID] {
					seen[ref.ID] = true
					bt.arcs[ownerRecord+"\x00"+ref.ID] = ref.ID
					if ref.Aging || !ref.Sent {
						mark = append(mark, ref.ID)
					}
				}
				return
			}
			short = true
			k := key{service, ref.IdentityKey}
			if _, ok := ids[k]; !ok {
				ids[k] = ""
				on, keys, values = append(on, service), append(keys, ref.Key), append(values, ref.Value)
			}
		})
		if short {
			missing = append(missing, gi)
		}
	}
	if len(services) == 0 {
		return nil
	}
	if !held {
		slices.Sort(services)
		if _, err := bt.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended(k, 0)) from unnest($1::text[]) k`, lockKeysOf(services)); err != nil {
			return fmt.Errorf("storage: land batch: hold the services' records: %w", err)
		}
	}
	// A record the batch names is heard, and sends a value: each is marked
	// once a day at most, and once as having sent one, so the sweep of aged
	// records leaves it to the record retention (writeUnmatchedRecords).
	if len(mark) > 0 {
		if _, err := bt.Exec(ctx, `update service_record s set heard_at = now(), sent_value = true from (
				select id from service_record where id = any($1::uuid[]) order by service_id, key_id, value for no key update) h
			where s.id = h.id`, mark); err != nil {
			return fmt.Errorf("storage: land batch: mark the records heard: %w", err)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	rows, err := bt.Query(ctx, `with u as (
			select distinct u.service, k.id as key_id, u.key, u.value from unnest($1::uuid[], $2::text[], $3::text[]) as u(service, key, value)
			join property_type_in_effect() k on k.name = u.key
		), made as (
			insert into service_record (service_id, key_id, value, heard_at, sent_value) select service, key_id, value, now(), true from u order by 1, 2, 3
			on conflict (service_id, key_id, value) do update set heard_at = service_record.heard_at, sent_value = true
			returning id, service_id, key_id, value)
		select m.service_id::text, u.key, u.value, m.id::text from made m join u on u.service = m.service_id and u.key_id = m.key_id and u.value = m.value`,
		on, keys, values)
	if err != nil {
		return fmt.Errorf("storage: land batch: keep the records heard: %w", err)
	}
	var k key
	var id string
	if _, err := pgx.ForEachRow(rows, []any{&k.service, &k.Key, &k.Value, &id}, func() error {
		ids[k] = id
		bt.arcs[ownerRecord+"\x00"+id] = id
		return nil
	}); err != nil {
		return fmt.Errorf("storage: land batch: keep the records heard: %w", err)
	}
	for _, gi := range missing {
		f := *groups[gi].Fanned
		f.Metrics, f.Properties = slices.Clone(f.Metrics), slices.Clone(f.Properties)
		f.Events, f.LogLines = slices.Clone(f.Events), slices.Clone(f.LogLines)
		refs := map[IdentityKey]*RecordRef{}
		each(&f, func(kind, owner *string, r **RecordRef) {
			if *r == nil || (*r).ID != "" {
				return
			}
			ref := refs[(*r).IdentityKey]
			if ref == nil {
				ref = &RecordRef{IdentityKey: (*r).IdentityKey, ID: ids[key{f.Writer.Component, (*r).IdentityKey}]}
				refs[ref.IdentityKey] = ref
			}
			*r = ref
			if *kind == ownerRecord {
				*owner = ref.ID
			}
		})
		// A key no property type holds any longer names no record, as on the
		// unmatched list.
		f.Metrics = slices.DeleteFunc(f.Metrics, func(m MetricSampleWrite) bool { return m.OwnerKind == ownerRecord && m.OwnerID == "" })
		f.Properties = slices.DeleteFunc(f.Properties, func(m PropertySampleWrite) bool { return m.OwnerKind == ownerRecord && m.OwnerID == "" })
		f.Events = slices.DeleteFunc(f.Events, func(m EventWrite) bool { return m.OwnerKind == ownerRecord && m.OwnerID == "" })
		f.LogLines = slices.DeleteFunc(f.LogLines, func(m LogLineWrite) bool { return m.OwnerKind == ownerRecord && m.OwnerID == "" })
		groups[gi].Fanned = &f
	}
	return nil
}

// recordServices is the services whose records the batch names, in order.
func (b IngestBatch) recordServices() []string {
	var out []string
	for _, g := range b.groups() {
		if g.Fanned != nil && !slices.Contains(out, g.Fanned.Writer.Component) {
			out = append(out, g.Fanned.Writer.Component)
		}
	}
	slices.Sort(out)
	return out
}

func lockKeysOf(services []string) []string {
	out := make([]string, len(services))
	for i, s := range services {
		out[i] = recordServiceLock(s)
	}
	return out
}
