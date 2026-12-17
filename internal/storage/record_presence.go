package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Whether a service still lists a record (#3633, Epic #3624). A record the
// service reported is missing in two cases: a complete read of the service's
// list left it out, or it was not reported for as long as its driver's
// record_every. Either sets missing_since on the record's live row, and any
// report of the record clears it. The server then writes record-presence on
// the component or system the record is about, with the service as the
// instance, only when the presence changes to live, missing or ended. A record
// the service never reported has no live row, so no read marks it.

// RecordReadWrite is one complete read of a service's record list: the key
// that names its records and the value of every record it listed. An empty
// Values is a complete read of no records.
type RecordReadWrite struct {
	Key    string
	Values []string
}

// recordRead is a group's complete record read and the service it was made
// for, the writer's component.
type recordRead struct {
	service string
	read    *RecordReadWrite
}

// recordReads is the record reads the batch records, in batch order: each
// group's but a refused group's. Of two reads of one key of one service, the
// later stands. Pure.
func recordReads(groups []landGroup, refused []GroupRefusal) []recordRead {
	skip := make(map[int]bool, len(refused))
	for _, r := range refused {
		skip[r.Index] = true
	}
	var out []recordRead
	for _, g := range groups {
		if g.whole || skip[g.index] || g.RecordRead == nil || g.Writer.Component == "" {
			continue
		}
		out = slices.DeleteFunc(out, func(r recordRead) bool {
			return r.service == g.Writer.Component && r.read.Key == g.RecordRead.Key
		})
		out = append(out, recordRead{service: g.Writer.Component, read: g.RecordRead})
	}
	return out
}

// recordReadServices is the services the reads were made for, each once.
func recordReadServices(reads []recordRead) []string {
	var out []string
	for _, r := range reads {
		if !slices.Contains(out, r.service) {
			out = append(out, r.service)
		}
	}
	return out
}

// markRecordsLeftOut sets missing_since, at the landing's own time, on each
// live record of the service on the read's key that the read left out and
// that is not missing already. One statement for each read, writing only the
// rows that change. A record never reported has no live row, so it stays
// never reported.
func markRecordsLeftOut(ctx context.Context, tx pgx.Tx, reads []recordRead) error {
	for _, r := range reads {
		values := r.read.Values
		if values == nil {
			values = []string{}
		}
		if _, err := tx.Exec(ctx, `update observation_relationship_live l set missing_since = now()
			from observation_relationship r
			where l.relationship_id = r.id and r.upstream_component_id = $1::uuid and r.ended_at is null
			  and r.key_id = (select t.id from property_type_in_effect() t where t.name = $2)
			  and l.missing_since is null and r.value <> all($3::text[])`, r.service, r.read.Key, values); err != nil {
			return fmt.Errorf("storage: land batch: mark the records the read of %s left out: %w", r.read.Key, err)
		}
	}
	return nil
}

// clearRecordsReported clears missing_since on each of the relationships whose
// record was just reported, in one statement that writes only the rows that
// are missing.
func (p *PG) clearRecordsReported(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := p.pool.Exec(ctx, `update observation_relationship_live set missing_since = null
		where relationship_id = any($1::uuid[]) and missing_since is not null`, ids); err != nil {
		return fmt.Errorf("storage: clear the records reported: %w", err)
	}
	return nil
}

// recordPresenceBatch bounds the properties one write of presence carries.
const recordPresenceBatch = 5000

// syncRecordPresence writes record-presence for each live record whose
// presence differs from the one last written, then notes what it wrote, so a
// presence is written once however often this runs. The presence is ended when
// the relationship has ended, missing while missing_since is set, else live.
// services and ids narrow it (nil for none): to the records of those services
// or to those relationships. Unknown is never written.
func (p *PG) syncRecordPresence(ctx context.Context, services, ids []string) error {
	for {
		rows, err := p.pool.Query(ctx, `
			select l.relationship_id::text,
				case when r.downstream_system_id is not null then 'system' else 'component' end,
				coalesce(r.downstream_component_id, r.downstream_system_id)::text, svc.name, x.presence
			from observation_relationship_live l
			join observation_relationship r on r.id = l.relationship_id
			join component svc on svc.id = r.upstream_component_id
			cross join lateral (select case when r.ended_at is not null then 'ended'
				when l.missing_since is not null then 'missing' else 'live' end as presence) x
			where ($1::uuid[] is null or r.upstream_component_id = any($1))
			  and ($2::uuid[] is null or l.relationship_id = any($2))
			  and l.presence_written is distinct from x.presence
			order by l.relationship_id limit $3`, services, ids, recordPresenceBatch)
		if err != nil {
			return fmt.Errorf("storage: records whose presence changed: %w", err)
		}
		var rel, kind, owner, svc, presence []string
		var r, k, o, s, pr string
		if _, err := pgx.ForEachRow(rows, []any{&r, &k, &o, &s, &pr}, func() error {
			rel, kind, owner, svc, presence = append(rel, r), append(kind, k), append(owner, o), append(svc, s), append(presence, pr)
			return nil
		}); err != nil {
			return fmt.Errorf("storage: records whose presence changed: %w", err)
		}
		if len(rel) == 0 {
			return nil
		}
		err = p.sampleWrite(ctx, "record presence", func(ctx context.Context, tx pgx.Tx) error {
			now, err := dbNow(ctx, tx)
			if err != nil {
				return err
			}
			writes := make([]PropertySampleWrite, len(rel))
			for i := range rel {
				writes[i] = PropertySampleWrite{OwnerKind: kind[i], OwnerID: owner[i], Key: writerclass.RecordPresence, Instance: svc[i], Value: presence[i], TS: now}
			}
			// Each owner is named by its id, which is its primary key, so the
			// batch is told so and does not look each one up again.
			bt := newBatchTx(tx)
			for i := range rel {
				bt.arcs[kind[i]+"\x00"+owner[i]] = owner[i]
			}
			if err := p.writePropertySamples(ctx, bt, gatewayWriter(writerclass.Process), writes, true); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `update observation_relationship_live l set presence_written = u.presence
				from unnest($1::uuid[], $2::text[]) u(id, presence) where l.relationship_id = u.id`, rel, presence)
			return err
		})
		if err != nil {
			return fmt.Errorf("storage: write record presence: %w", err)
		}
		if len(rel) < recordPresenceBatch {
			return nil
		}
	}
}

// serviceUnheardSQL is whether the service component c (an SQL expression) is
// not heard: it has an open outage-level alarm (a pushed service's not-heard,
// a polled one's reachability) or an endpoint that reads down.
func serviceUnheardSQL(c string) string {
	return `(exists (select 1 from alarm a join severity_level lv on lv.name = a.severity
			where a.component_id = ` + c + ` and a.cleared_at is null and lv.health_effect = 'outage')
		or exists (select 1 from endpoint ep where ep.component = ` + c + ` and ` + latestReachSQL(c, "ep.name") + ` = 'down'))`
}

// recordDueArrays is each driver's record_every for each key and kind of
// subject, as arrays to hand a statement: driver ids, keys, kinds (” for
// either) and seconds. One read; a spec that does not parse has none.
func recordDueArrays(ctx context.Context, q querier) (ids, keys, kinds []string, secs []float64, err error) {
	rows, err := q.Query(ctx, `select d.id::text, d.spec from driver d where d.spec is not null
		and exists (select 1 from jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) e
			where coalesce(e->>'record_every', '') <> '') order by d.id`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("storage: drivers that say how often a record is reported: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("storage: drivers that say how often a record is reported: %w", err)
		}
		sp, err := driver.Parse(raw)
		if err != nil {
			continue
		}
		for _, d := range sp.RecordDues() {
			ids, keys, kinds, secs = append(ids, id), append(keys, d.Key), append(kinds, d.For), append(secs, d.Every.Seconds())
		}
	}
	return ids, keys, kinds, secs, rows.Err()
}

// RecordPresencePass is the server clock's pass over how long each record has
// gone unreported (#3633). It does four things, each over the whole set: it
// notes which services that declare a record_every are heard; it marks as
// missing each live record not reported for its record_every; and it writes
// the presence of every record that changed. All times are the database's.
//
// A record goes missing for want of a report only while its service is heard.
// While the service has an open outage alarm or its endpoint reads down, the
// outage is the service's, so no record goes missing, and when the service is
// heard again each record has a whole record_every to be reported before it is
// missing. Time when no server was listening (a gap longer than HeardGap since
// the last pass) counts the same way, as it does for heard ages.
//
// It returns how many records it marked missing.
func (p *PG) RecordPresencePass(ctx context.Context) (int, error) {
	ids, keys, kinds, secs, err := recordDueArrays(ctx, p.pool)
	if err != nil {
		return 0, err
	}
	marked := 0
	if len(ids) > 0 {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return 0, fmt.Errorf("storage: begin record presence pass: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var now time.Time
		if err := tx.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
			return 0, fmt.Errorf("storage: read database time: %w", err)
		}
		var last *time.Time
		if err := tx.QueryRow(ctx, `select (select checked_at from record_presence_pass for update)`).Scan(&last); err != nil {
			return 0, fmt.Errorf("storage: when the record presence pass last ran: %w", err)
		}
		if _, err := tx.Exec(ctx, `insert into record_presence_pass (checked_at) values ($1)
			on conflict (only_row) do update set checked_at = excluded.checked_at`, now); err != nil {
			return 0, fmt.Errorf("storage: note the record presence pass: %w", err)
		}
		gap := last != nil && now.Sub(*last) > HeardGap
		if _, err := tx.Exec(ctx, `
			insert into record_presence_watch as w (component_id, unheard_since, resumed_at)
			select s.id, case when `+serviceUnheardSQL("s.id")+` then $5::timestamptz end, case when $6 then $5::timestamptz end
			from (select distinct r.upstream_component_id as id from observation_relationship r
				join component svc on svc.id = r.upstream_component_id
				join product pr on pr.id = svc.product_id
				join property_type_in_effect() t on t.id = r.key_id
				join unnest($1::uuid[], $2::text[], $3::text[], $4::float8[]) e(driver_id, key, kind, secs)
					on e.driver_id = pr.driver_id and e.key = t.name
				where r.ended_at is null) s
			order by s.id
			on conflict (component_id) do update set
				unheard_since = case when excluded.unheard_since is not null then coalesce(w.unheard_since, excluded.unheard_since) end,
				resumed_at = case when excluded.unheard_since is null and w.unheard_since is not null then $5::timestamptz
					when $6 then $5::timestamptz else w.resumed_at end
			where (excluded.unheard_since is not null) <> (w.unheard_since is not null) or $6`,
			ids, keys, kinds, secs, now, gap); err != nil {
			return 0, fmt.Errorf("storage: note which services with records are heard: %w", err)
		}
		tag, err := tx.Exec(ctx, `
			update observation_relationship_live l
			set missing_since = greatest(l.last_reported_at, coalesce(w.resumed_at, l.last_reported_at)) + e.secs * interval '1 second'
			from observation_relationship r
			join component svc on svc.id = r.upstream_component_id
			join product pr on pr.id = svc.product_id
			join property_type_in_effect() t on t.id = r.key_id
			join unnest($1::uuid[], $2::text[], $3::text[], $4::float8[]) e(driver_id, key, kind, secs)
				on e.driver_id = pr.driver_id and e.key = t.name
				and (e.kind = '' or e.kind = case when r.downstream_system_id is not null then 'system' else 'component' end)
			left join record_presence_watch w on w.component_id = svc.id
			where l.relationship_id = r.id and r.ended_at is null and l.missing_since is null and w.unheard_since is null
			  and greatest(l.last_reported_at, coalesce(w.resumed_at, l.last_reported_at)) + e.secs * interval '1 second' < $5::timestamptz`,
			ids, keys, kinds, secs, now)
		if err != nil {
			return 0, fmt.Errorf("storage: mark the records not reported in time: %w", err)
		}
		marked = int(tag.RowsAffected())
		if err := tx.Commit(ctx); err != nil {
			return 0, fmt.Errorf("storage: commit record presence pass: %w", err)
		}
	}
	return marked, p.syncRecordPresence(ctx, nil, nil)
}
