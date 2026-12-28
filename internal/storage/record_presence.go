package storage

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Whether a service still lists a record (#3633, Epic #3624). A record the
// service reported is missing in two cases: a complete read of the service's
// list left it out, or it was not reported for as long as its driver's
// record_every. Either sets missing_since on the record's live row, and any
// report of the record clears it. The server then writes listed-by-service on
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

// noteRecordsRead applies each complete read to the service's live records on
// the read's key, at the landing's own time. One the read left out is missing
// from now on. One it listed is reported, with or without a value of its own,
// so it is not missing. One statement for each read, writing only the rows
// that change: a listed record whose values were just stamped is left alone.
// The listed values are joined as a set, not compared one by one with each
// record. A record never reported has no live row, so it stays never reported.
func noteRecordsRead(ctx context.Context, tx pgx.Tx, reads []recordRead) error {
	for _, r := range reads {
		values := r.read.Values
		if values == nil {
			values = []string{}
		}
		if _, err := tx.Exec(ctx, `update manages_relationship_live l
			set missing_since = case when v.value is null then now() end,
				last_reported_at = case when v.value is null then l.last_reported_at else now() end
			from manages_relationship r
			left join (select distinct u.value from unnest($3::text[]) u(value)) v on v.value = r.value
			where l.relationship_id = r.id and r.upstream_component_id = $1::uuid and r.ended_at is null
			  and r.key_id = (select t.id from property_type_in_effect() t where t.name = $2)
			  and case when v.value is null then l.missing_since is null
				else l.missing_since is not null or l.last_reported_at < now() - $4::interval end`,
			r.service, r.read.Key, values, liveStampEvery); err != nil {
			return fmt.Errorf("storage: land batch: note the records the read of %s listed: %w", r.read.Key, err)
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
	if _, err := p.pool.Exec(ctx, `update manages_relationship_live set missing_since = null
		where relationship_id = any($1::uuid[]) and missing_since is not null`, ids); err != nil {
		return fmt.Errorf("storage: clear the records reported: %w", err)
	}
	return nil
}

// recordPresenceAfterRead lets a test stop a sync between its first read and
// its write, keyed by service id. A hook runs once.
var recordPresenceAfterRead sync.Map

// recordPresenceBeforeWrite is the same, stopping it inside the write, after
// it has worked out each presence.
var recordPresenceBeforeWrite sync.Map

// recordPresenceBatch bounds the pairs one read of changed presence finds.
const recordPresenceBatch = 5000

// recordPresenceWrite bounds the pairs one transaction writes. It holds a lock
// that all property series share (propertyLocks) for each owner, to its end, and
// a landing about any owner of those locks waits. So a large service that goes
// quiet is written in many short transactions, which hold few locks at a time.
//
// 100 is measured (ADR-3765). At 1,000, one held about 640 of the 1,024 locks for
// a tenth of a second, and nearly every landing of many owners waited for it.
// Below 100 the waits hardly shrink and the whole pass takes much longer.
const recordPresenceWrite = 100

// relationshipPresenceSQL is the presence of one relationship r with its live
// row l: ended once it has ended, missing while missing_since is set, else
// live.
const relationshipPresenceSQL = `case when r.ended_at is not null then 'ended' when l.missing_since is not null then 'missing' else 'live' end`

// lockPresencePairsSQL locks the live rows of the (service, owner) pairs, in a
// fixed order. It finds the relationships of each pair by its owner, on the
// index that each kind of owner has. A plain join reads the service's whole
// list instead, once for every write of a pass; "offset 0" keeps Postgres from
// making it one.
const lockPresencePairsSQL = `
	select l.relationship_id from manages_relationship_live l
	join (select o.id from unnest($1::uuid[], $2::uuid[]) c(service, owner)
		cross join lateral (select r.id from manages_relationship r
			where r.upstream_component_id = c.service
			  and (r.downstream_component_id = c.owner or r.downstream_system_id = c.owner)
			offset 0) o) p on p.id = l.relationship_id
	order by l.relationship_id for update of l`

// presencePairsSQL reads, for each (service, owner) pair, the presence it has
// now, the instance and presence last noted, the service's name, and each of
// the pair's relationships with its own presence. It is run inside the write,
// after the pair's live rows are locked.
const presencePairsSQL = `
	select c.service::text, c.kind, c.owner::text, coalesce(svc.name, st.instance), d.presence, st.instance, st.presence,
		coalesce(d.rels, '{}'), coalesce(d.rel_presences, '{}')
	from unnest($1::uuid[], $2::uuid[], $3::text[]) c(service, owner, kind)
	left join component svc on svc.id = c.service
	left join record_presence_state st on st.service_id = c.service and st.owner_id = c.owner
	left join lateral (
		select case when bool_or(r.ended_at is null and l.missing_since is not null) then 'missing'
			when bool_or(r.ended_at is null) then 'live' else 'ended' end as presence,
			array_agg(l.relationship_id::text order by l.relationship_id) as rels,
			array_agg(` + relationshipPresenceSQL + ` order by l.relationship_id) as rel_presences
		from manages_relationship r
		join manages_relationship_live l on l.relationship_id = r.id
		where r.upstream_component_id = c.service
		  and (r.downstream_component_id = c.owner or r.downstream_system_id = c.owner)
		having count(*) > 0) d on true
	order by c.service, c.owner`

// syncRecordPresence writes listed-by-service where it changed, then notes what
// it wrote, so a presence is written once however often this runs.
//
// The property has one value for each owner and service, however many records
// the service has about that owner. So the value is worked out for the pair,
// not for each record: missing if any live record of the pair is missing, else
// live if any is live, else ended. A relationship's own presence only marks
// which pairs to look at again. A service renamed since its value was written
// has the old instance ended and the new one written. A pair left with no
// relationship at all (every one purged) reads as ended.
//
// services and ids narrow the pairs found by a changed relationship (nil for
// none): to the records of those services or to those relationships. The pairs
// of a renamed service or a purged relationship are looked for only when both
// are nil, which is the clock's pass. Unknown is never written.
func (p *PG) syncRecordPresence(ctx context.Context, services, ids []string) error {
	if services == nil && ids == nil {
		// An owner that is gone takes its values with it. A service that is
		// gone has its value ended below, and its row goes once that is done.
		if _, err := p.pool.Exec(ctx, `delete from record_presence_state s
			where (not exists (select 1 from component c where c.id = s.owner_id) and not exists (select 1 from system y where y.id = s.owner_id))
			   or (s.presence = 'ended' and not exists (select 1 from component c where c.id = s.service_id))`); err != nil {
			return fmt.Errorf("storage: drop the record presence of what is gone: %w", err)
		}
	}
	for {
		rows, err := p.pool.Query(ctx, `
			with cand as (
				select r.upstream_component_id as service,
					case when r.downstream_system_id is not null then 'system' else 'component' end as kind,
					coalesce(r.downstream_component_id, r.downstream_system_id) as owner
				from manages_relationship_live l
				join manages_relationship r on r.id = l.relationship_id
				where ($1::uuid[] is null or r.upstream_component_id = any($1))
				  and ($2::uuid[] is null or l.relationship_id = any($2))
				  and l.presence_written is distinct from `+relationshipPresenceSQL+`
				union
				select s.service_id, s.owner_kind, s.owner_id
				from record_presence_state s join component c on c.id = s.service_id
				where $1::uuid[] is null and $2::uuid[] is null and s.instance <> c.name
				union
				select s.service_id, s.owner_kind, s.owner_id
				from record_presence_state s
				where $1::uuid[] is null and $2::uuid[] is null and s.presence <> 'ended'
				  and not exists (select 1 from manages_relationship r
					join manages_relationship_live l on l.relationship_id = r.id
					where r.upstream_component_id = s.service_id
					  and (r.downstream_component_id = s.owner_id or r.downstream_system_id = s.owner_id))
			)
			select c.service::text, c.kind, c.owner::text from cand c
			order by c.service, c.owner limit $3`, services, ids, recordPresenceBatch)
		if err != nil {
			return fmt.Errorf("storage: records whose presence changed: %w", err)
		}
		var pairService, pairOwner, pairKind []string
		var sv, o string
		var k string
		if _, err := pgx.ForEachRow(rows, []any{&sv, &k, &o}, func() error {
			pairService, pairOwner, pairKind = append(pairService, sv), append(pairOwner, o), append(pairKind, k)
			return nil
		}); err != nil {
			return fmt.Errorf("storage: records whose presence changed: %w", err)
		}
		if len(pairService) == 0 {
			return nil
		}
		runPresenceHooks(&recordPresenceAfterRead, pairService)
		for at := 0; at < len(pairService); at += recordPresenceWrite {
			to := min(at+recordPresenceWrite, len(pairService))
			if err := p.writeRecordPresence(ctx, pairService[at:to], pairOwner[at:to], pairKind[at:to]); err != nil {
				return fmt.Errorf("storage: write record presence: %w", err)
			}
		}
		if len(pairService) < recordPresenceBatch {
			return nil
		}
	}
}

// writeRecordPresence writes the presence of these (service, owner) pairs in
// one transaction: at most recordPresenceWrite of them.
func (p *PG) writeRecordPresence(ctx context.Context, pairService, pairOwner, pairKind []string) error {
	return p.sampleWrite(ctx, "record presence", func(ctx context.Context, tx pgx.Tx) error {
		// The marks and the property locks of the pairs' owners before their live
		// rows, the order a landing takes them in (Locking): it holds the locks
		// when it notes what a service's list named, and an owner it reports on can
		// share a lock with an owner here (#3765).
		// Each owner is named by its id, which is its primary key, so the
		// batch is told so and does not look each one up again.
		bt := newBatchTx(tx)
		about := IngestGroup{Writer: gatewayWriter(writerclass.Process)}
		for i, id := range pairOwner {
			bt.arcs[pairKind[i]+"\x00"+id] = id
			about.Properties = append(about.Properties, PropertySampleWrite{OwnerKind: pairKind[i], OwnerID: id, Key: writerclass.ListedByService})
		}
		if err := p.lockGroups(ctx, bt, []landGroup{{IngestGroup: about}}); err != nil {
			return err
		}
		// The pairs above are only a hint. Lock the live rows of the pairs
		// in a fixed order, then work out each presence, so that no
		// landing changes a row between the read and the write. A pass
		// that waits here reads what the one before it committed.
		if _, err := tx.Exec(ctx, lockPresencePairsSQL, pairService, pairOwner); err != nil {
			return err
		}
		var rowService, kind, owner, svcName, presence, oldInstance, oldPresence []string
		rows, err := tx.Query(ctx, presencePairsSQL, pairService, pairOwner, pairKind)
		if err != nil {
			return err
		}
		var sv, k, o, n string
		var now, oi, op *string
		var rel, relPresence, relIDs, relPresences []string
		if _, err := pgx.ForEachRow(rows, []any{&sv, &k, &o, &n, &now, &oi, &op, &relIDs, &relPresences}, func() error {
			rel, relPresence = append(rel, relIDs...), append(relPresence, relPresences...)
			rowService, kind, owner, svcName = append(rowService, sv), append(kind, k), append(owner, o), append(svcName, n)
			presence = append(presence, textOf(now))
			oldInstance, oldPresence = append(oldInstance, textOf(oi)), append(oldPresence, textOf(op))
			return nil
		}); err != nil {
			return err
		}
		runPresenceHooks(&recordPresenceBeforeWrite, pairService)
		dbTime, err := dbNow(ctx, tx)
		if err != nil {
			return err
		}
		var writes []PropertySampleWrite
		var stService, stOwner, stKind, stInstance, stPresence []string
		for i := range rowService {
			want := presence[i]
			if want == "" {
				want = "ended" // every relationship of the pair is gone
			}
			renamed := oldInstance[i] != "" && oldInstance[i] != svcName[i]
			if renamed && oldPresence[i] != "ended" {
				writes = append(writes, PropertySampleWrite{OwnerKind: kind[i], OwnerID: owner[i], Key: writerclass.ListedByService, Instance: oldInstance[i], Value: "ended", TS: dbTime})
			}
			written := oldPresence[i]
			if renamed || oldInstance[i] == "" {
				written = ""
			}
			if want != written && !(want == "ended" && written == "") {
				writes = append(writes, PropertySampleWrite{OwnerKind: kind[i], OwnerID: owner[i], Key: writerclass.ListedByService, Instance: svcName[i], Value: want, TS: dbTime})
			}
			if want == "ended" && written == "" && oldInstance[i] == "" {
				continue // nothing was ever written, so there is nothing to end
			}
			stService, stOwner, stKind = append(stService, rowService[i]), append(stOwner, owner[i]), append(stKind, kind[i])
			stInstance, stPresence = append(stInstance, svcName[i]), append(stPresence, want)
		}
		if len(writes) > 0 {
			if err := p.writePropertySamples(ctx, bt, gatewayWriter(writerclass.Process), writes, true); err != nil {
				return err
			}
		}
		if len(stService) > 0 {
			if _, err := tx.Exec(ctx, `insert into record_presence_state as s (service_id, owner_id, owner_kind, instance, presence)
				select * from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[])
				on conflict (service_id, owner_id) do update set instance = excluded.instance, presence = excluded.presence
				where (s.instance, s.presence) is distinct from (excluded.instance, excluded.presence)`,
				stService, stOwner, stKind, stInstance, stPresence); err != nil {
				return err
			}
		}
		// Note each relationship's presence as it was read above, not as it
		// is now: one that ended or was made since then still differs from
		// what is noted, so the next pass looks at its pair again. A system
		// with the service in a slot is marked for its rules in the same statement
		// (#3756), whichever of the service's links to it the slot hangs on: they
		// read whether any of them is listed.
		_, err = tx.Exec(ctx, `with noted as (
				update manages_relationship_live l set presence_written = x.presence
				from unnest($1::uuid[], $2::text[]) x(id, presence)
				where l.relationship_id = x.id and l.presence_written is distinct from x.presence
				returning l.relationship_id)
			insert into system_event_rule_due (system_id)
			select distinct f.system_id from noted n join manages_relationship r on r.id = n.relationship_id
			join slot_fill f on f.system_id = r.downstream_system_id
			join manages_relationship fl on fl.id = f.manages_relationship_id and fl.upstream_component_id = r.upstream_component_id`, rel, relPresence)
		return err
	})
}

// runPresenceHooks runs, once, the hook a test set for any of the services.
func runPresenceHooks(hooks *sync.Map, services []string) {
	for _, sv := range services {
		if f, ok := hooks.LoadAndDelete(sv); ok {
			f.(func())()
		}
	}
}

// textOf is the text a nullable column holds, empty for null.
func textOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// serviceUnheardSQL is whether the service c (an SQL expression) is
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
// gone unreported (#3633). It does three things, each over the whole set: it
// notes which services that declare a record_every are heard; it marks as
// missing each live record not reported for its record_every; and it writes
// the presence of every record that changed. All times are the database's.
//
// A record goes missing for want of a report only while its service is heard.
// While the service has an open outage alarm or its endpoint reads down, the
// outage is the service's, so no record goes missing, and when the service is
// heard again each record has a whole record_every to be reported before it is
// missing. Time when no server was listening (a gap longer than HeardGap since
// the last pass, or no pass yet) counts the same way, as it does for heard ages.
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
		// The first pass of all is a gap too: nobody knows how long the records
		// went unwatched before it.
		gap := last == nil || now.Sub(*last) > HeardGap
		if _, err := tx.Exec(ctx, `
			insert into record_presence_watch as w (component_id, unheard_since, resumed_at)
			select s.id, case when `+serviceUnheardSQL("s.id")+` then $5::timestamptz end, case when $6 then $5::timestamptz end
			from (select distinct r.upstream_component_id as id from manages_relationship r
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
			update manages_relationship_live l
			set missing_since = greatest(l.last_reported_at, coalesce(w.resumed_at, l.last_reported_at)) + e.secs * interval '1 second'
			from manages_relationship r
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
