package storage

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// The compared fields of each record a service reports (#3760), linked or
// not, kept in the batch's own transaction. A batch whose records say what
// they said before writes nothing.

// ServiceRecordWrite is one record a batch named and its fields a driver
// compares, as text.
type ServiceRecordWrite struct {
	ServiceID string
	Key       string
	Value     string
	Fields    map[string]string
}

// recordFieldMax is the longest field value that is compared, in characters;
// the table's CHECK holds the same bound.
const recordFieldMax = 256

// writeServiceRecords keeps the fields of every record in the batch, one
// statement however many there are. Only a field whose value changed is
// written, and a record is kept only while it is linked or on the service's
// unmatched list, so the list's bound holds here too.
func writeServiceRecords(ctx context.Context, tx pgx.Tx, recs []ServiceRecordWrite) error {
	type at struct{ service, key, value, field string }
	seen := map[at]int{}
	var services, keys, values, fields, says []string
	for _, r := range recs {
		for f, v := range r.Fields {
			if n := utf8.RuneCountInString(v); n < 1 || n > recordFieldMax {
				continue
			}
			k := at{r.ServiceID, r.Key, r.Value, f}
			if i, ok := seen[k]; ok {
				says[i] = v
				continue
			}
			seen[k] = len(says)
			services, keys, values = append(services, r.ServiceID), append(keys, r.Key), append(values, r.Value)
			fields, says = append(fields, f), append(says, v)
		}
	}
	if len(says) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		with named as (
			select kt.name, kt.id from property_type_in_effect() kt where kt.name = any($2::text[]) or kt.name = any($4::text[])
		), changed as (
			select u.service, k.id as key_id, u.value, f.id as field_key_id, u.says
			from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[]) as u(service, key, value, field, says)
			join named k on k.name = u.key
			join named f on f.name = u.field
			left join service_record_field have on have.service_id = u.service and have.key_id = k.id and have.value = u.value and have.field_key_id = f.id
			where have.field_value is distinct from u.says
			  and (exists (select 1 from observation_relationship r where r.upstream_component_id = u.service and r.key_id = k.id and r.value = u.value and r.ended_at is null)
			    or exists (select 1 from unmatched_record m where m.observed_by_id = u.service and m.key_id = k.id and m.value = u.value))
		), rec as (
			insert into service_record (service_id, key_id, value)
			select distinct service, key_id, value from changed order by 1, 2, 3
			on conflict do nothing
		)
		insert into service_record_field (service_id, key_id, value, field_key_id, field_value)
		select service, key_id, value, field_key_id, says from changed order by 1, 2, 3, 4
		on conflict (service_id, key_id, value, field_key_id) do update set field_value = excluded.field_value`,
		services, keys, values, fields, says); err != nil {
		return fmt.Errorf("storage: keep what the batch's records say: %w", err)
	}
	return nil
}
