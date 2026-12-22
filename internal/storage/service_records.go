package storage

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// The fields of each record a service reports (#3760), linked or not, kept in
// the batch's own transaction. A batch whose records say what they said
// before writes nothing.

// ServiceRecordWrite is one record a batch named: the fields a driver compares,
// as text, and, for one no relationship names, the latest value of each metric
// and property it sent, kept for a person to read.
type ServiceRecordWrite struct {
	ServiceID string
	Key       string
	Value     string
	Fields    map[string]string
	Values    []RecordValue
	// polled is a record an outpost read from the service, which the landing
	// sets from the batch's writer: a pushed one proves nothing of the
	// component it is about to another service's match (#3889).
	polled bool
}

// RecordValue is the latest value of one metric or property a record sent, as
// text.
type RecordValue struct {
	Name   string
	Metric bool
	Value  string
}

// recordFieldMax is the longest field value that is kept, in characters; the
// table's CHECK holds the same bound.
const recordFieldMax = 256

// writeServiceRecords keeps the fields of every record in the batch, one
// statement however many there are. Only a field whose value changed is
// written. Every record with a compared field is kept, however many the
// service reports: the pass matches each. A value kept to read is written
// only for a record on the service's unmatched list with no live link, so the
// list's bound holds for those.
func writeServiceRecords(ctx context.Context, tx pgx.Tx, recs []ServiceRecordWrite) error {
	type at struct {
		service, key, value, field string
		metric                     bool
	}
	seen := map[at]int{}
	var services, keys, values, fields, kinds, says []string
	var polled []bool
	keep := func(r ServiceRecordWrite, field, kind, v string) {
		if n := utf8.RuneCountInString(v); n < 1 || n > recordFieldMax {
			return
		}
		k := at{r.ServiceID, r.Key, r.Value, field, kind == "m"}
		if i, ok := seen[k]; ok {
			// A compared field is kept as compared, and the last value wins.
			if kinds[i] != "c" || kind == "c" {
				kinds[i], says[i], polled[i] = kind, v, r.polled
			}
			return
		}
		seen[k] = len(says)
		services, keys, values = append(services, r.ServiceID), append(keys, r.Key), append(values, r.Value)
		fields, kinds, says = append(fields, field), append(kinds, kind), append(says, v)
		polled = append(polled, r.polled)
	}
	for _, r := range recs {
		for f, v := range r.Fields {
			keep(r, f, "c", v)
		}
		for _, v := range r.Values {
			kind := "p"
			if v.Metric {
				kind = "m"
			}
			keep(r, v.Name, kind, v.Value)
		}
	}
	if len(says) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		with u as materialized (
			select * from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::bool[]) as u(service, key, value, field, kind, says, polled)
		), keyt as materialized (
			select k.id, k.name from property_type_in_effect() k where k.name in (select distinct key from u)
		), ft as materialized (
			-- Each name is looked up once, however many records sent it.
			select f.field, f.kind, case when f.kind = 'm' then (select mf.id from metric_type_in_effect() mf where mf.name = f.field)
				else (select pf.id from property_type_in_effect() pf where pf.name = f.field) end as id
			from (select distinct field, kind from u) f
		), readable as materialized (
			-- A value kept to read is kept only for a record on the unmatched
			-- list with no live link, looked at once per record.
			select r.service, r.key_id, r.value from (select distinct u.service, k.id as key_id, u.value from u join keyt k on k.name = u.key where u.kind <> 'c') r
			where exists (select 1 from unmatched_record m where m.upstream_component_id = r.service and m.key_id = r.key_id and m.value = r.value)
			  and not exists (select 1 from manages_relationship o where o.upstream_component_id = r.service and o.key_id = r.key_id
				and o.value = r.value and o.ended_at is null)
		), input as (
			select u.service, k.id as key_id, u.value, ft.id as field_key_id, case when u.kind <> 'm' then ft.id end as property_type_id,
				case when u.kind = 'm' then ft.id end as metric_type_id, u.kind = 'c' as compared, u.says, u.kind = 'c' and u.polled as polled
			from u join keyt k on k.name = u.key join ft on ft.field = u.field and ft.kind = u.kind
			where ft.id is not null
			  and (u.kind = 'c' or exists (select 1 from readable x where x.service = u.service and x.key_id = k.id and x.value = u.value))
		), changed as materialized (
			select i.*, have.service_id is null as fresh from input i
			left join service_record_field have on have.service_id = i.service and have.key_id = i.key_id and have.value = i.value
				and have.field_key_id = i.field_key_id
			where have.said_value is distinct from i.says or (i.compared and not coalesce(have.compared, false))
				-- What an outpost reads now was not known to be read before.
				or (i.polled and not coalesce(have.polled, false))
				-- A value of a record on the unmatched list, heard again, says so at
				-- most once a minute.
				or (have.said_at < now() - interval '1 minute'
					and exists (select 1 from readable x where x.service = i.service and x.key_id = i.key_id and x.value = i.value))
		), held as materialized (
			-- The records already kept that this landing writes, locked in one
			-- pass in the order the matching pass locks them: one last heard
			-- more than a day ago, which is marked heard (so one not heard for
			-- the unmatched list's age can go), and one that gains a field,
			-- whose new row would otherwise lock it later, out of that order.
			-- A record heard today that gains nothing is not locked at all.
			select o.service_id, o.key_id, o.value, o.heard_at < now() - interval '1 day' as stale from service_record o
			join (select distinct u.service, k.id as key_id, u.value from u join keyt k on k.name = u.key) h
				on o.service_id = h.service and o.key_id = h.key_id and o.value = h.value
			where o.heard_at < now() - interval '1 day'
				or exists (select 1 from changed c where c.fresh and c.service = o.service_id and c.key_id = o.key_id and c.value = o.value)
			order by 1, 2, 3
			for no key update of o
		), touched as (
			update service_record s set heard_at = now() from held h
			where h.stale and s.service_id = h.service_id and s.key_id = h.key_id and s.value = h.value
		), rec as (
			insert into service_record (service_id, key_id, value)
			select distinct service, key_id, value from changed where fresh order by 1, 2, 3
			on conflict do nothing
		)
		insert into service_record_field (service_id, key_id, value, property_type_id, metric_type_id, compared, said_value, polled)
		select service, key_id, value, property_type_id, metric_type_id, compared, says, polled from changed
		order by service, key_id, value, coalesce(property_type_id, metric_type_id)
		on conflict (service_id, key_id, value, field_key_id) do update set said_value = excluded.said_value, said_at = now(), compared = service_record_field.compared or excluded.compared,
			-- A push of the value already there takes nothing from what was read.
			polled = excluded.polled or (service_record_field.polled and service_record_field.said_value = excluded.said_value)`,
		services, keys, values, fields, kinds, says, polled); err != nil {
		return fmt.Errorf("storage: keep what the batch's records say: %w", err)
	}
	return nil
}
