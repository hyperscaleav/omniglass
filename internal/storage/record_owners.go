package storage

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// The ingest's read of where each record goes (#1282, #3633): every record one
// batch names, resolved in one statement against the live relationships of
// the component that reported it: its manages rows, and a booking service's
// schedules rows. It runs in the ingest's
// system mode, as the rest of ingest does: who may place a record was checked
// when the relationship was made (link_rights.go, #3889), and the landing reads
// the relationship again in its own transaction (fanGroups).

// IdentityKey is one record a sample names: its key and value.
type IdentityKey struct {
	Key   string
	Value string
}

// IdentityOwner is what a record is about, by kind and id, and the
// relationship that says so (by type and id): a manages row is where the
// batch's last-reported stamp lands, and either type's is the row the landing
// checks is still live.
type IdentityOwner struct {
	Kind             string
	ID               string
	RelationshipType string
	RelationshipID   string
}

// IdentityResolution is one batch's records resolved on one service: the
// service's name (a sample about another owner names it in source) and what
// each placed record is about. A record absent from Owners is unmatched.
type IdentityResolution struct {
	ManagedByName string
	Owners        map[IdentityKey]IdentityOwner
	// Records is the row of each record the batch named that has one.
	Records map[IdentityKey]*RecordRef
}

// ResolveRecordOwners resolves, in one read, the records named on each
// service (by its id) against that service's own live relationships alone: an outpost's tick names a service per task group (#1582), a push
// names one. The result holds a resolution per service that exists; a service
// that is no uuid, or no longer exists, is absent from the answer.
func (p *PG) ResolveRecordOwners(ctx context.Context, ids map[string][]IdentityKey) (map[string]*IdentityResolution, error) {
	var services, on, keys, values []string
	for c, cids := range ids {
		if !isUUID(c) || len(cids) == 0 {
			continue
		}
		services = append(services, c)
		for _, id := range cids {
			on, keys, values = append(on, c), append(keys, id.Key), append(values, id.Value)
		}
	}
	if len(services) == 0 {
		return nil, nil
	}
	// Written from the service's own relationships, so a batch that names them
	// all reads them in one pass and a batch that names a few searches the
	// live record index. Starting from the batch's records instead searched
	// the index once for each, two to four times the cost at 5,000 records.
	rows, err := p.pool.Query(ctx, `
		select c.id::text, c.name, r.key, r.value, r.kind, r.owner, r.relationship_type, r.id, false
		from component c
		left join lateral (
			select t.name as key, o.value, o.id::text as id, o.relationship_type,
				case when o.downstream_system_id is not null then 'system' else 'component' end as kind,
				coalesce(o.downstream_component_id, o.downstream_system_id)::text as owner
			from `+recordRows+` o
			join property_type_in_effect() t on t.id = o.key_id
			join unnest($2::uuid[], $3::text[], $4::text[]) as u(service, key, value)
				on u.service = c.id and u.key = t.name and u.value = o.value
			where o.upstream_component_id = c.id and o.ended_at is null) r on true
		where c.id = any($1::uuid[])
		union all
		select s.service_id::text, '', u.key, s.value, 'record', s.id::text, s.proposal::text, (s.heard_at < now() - interval '1 day')::text, s.sent_value
		from (select distinct u.service, k.id as key_id, u.key, u.value from unnest($2::uuid[], $3::text[], $4::text[]) as u(service, key, value)
			join property_type_in_effect() k on k.name = u.key) u
		join service_record s on s.service_id = u.service and s.key_id = u.key_id and s.value = u.value`, services, on, keys, values)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve the records: %w", err)
	}
	defer rows.Close()
	out := make(map[string]*IdentityResolution, len(services))
	type recordOf struct {
		service string
		ref     *RecordRef
	}
	var refs []recordOf
	for rows.Next() {
		var id, name string
		var k, v, kind, owner, relType, rel *string
		var sent bool
		if err := rows.Scan(&id, &name, &k, &v, &kind, &owner, &relType, &rel, &sent); err != nil {
			return nil, fmt.Errorf("storage: resolve the records: %w", err)
		}
		res := out[id]
		if kind != nil && *kind == ownerRecord {
			ref := &RecordRef{IdentityKey: IdentityKey{Key: *k, Value: *v}, ID: *owner, Aging: *rel == "true", Sent: sent}
			if ref.Proposal, err = strconv.Atoi(*relType); err != nil {
				return nil, fmt.Errorf("storage: resolve the records: %w", err)
			}
			refs = append(refs, recordOf{id, ref})
			continue
		}
		if res == nil {
			res = &IdentityResolution{ManagedByName: name, Owners: map[IdentityKey]IdentityOwner{}, Records: map[IdentityKey]*RecordRef{}}
			out[id] = res
		}
		if k != nil {
			res.Owners[IdentityKey{Key: *k, Value: *v}] = IdentityOwner{Kind: *kind, ID: *owner, RelationshipType: *relType, RelationshipID: *rel}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: resolve the records: %w", err)
	}
	rows.Close()
	for _, r := range refs {
		if res := out[r.service]; res != nil {
			res.Records[r.ref.IdentityKey] = r.ref
		}
	}
	// Each manages relationship whose record the batch named is stamped
	// as last reported now (absorbing #3607's last-named stamp), by the
	// coalesced stamp an endpoint's last-seen time uses: one statement per
	// batch, a write per relationship at most every few seconds.
	var reported []string
	for _, res := range out {
		for _, o := range res.Owners {
			// A schedules row keeps no presence: nothing is stamped for it.
			if o.RelationshipType == relationship.TypeManages {
				reported = append(reported, o.RelationshipID)
			}
		}
	}
	if err := managesLive.stamp(ctx, p.pool, reported, liveStampEvery); err != nil {
		return nil, fmt.Errorf("storage: stamp the records reported: %w", err)
	}
	// A record reported is listed again: it is no longer missing, and its
	// presence is written if it changed (a first report is a change).
	if err := p.clearRecordsReported(ctx, reported); err != nil {
		return nil, err
	}
	if err := p.syncRecordPresence(ctx, nil, reported); err != nil {
		slog.Warn("record presence write failed", "facility", "ingest", "error", err.Error())
	}
	return out, nil
}

// managesLive is a manages relationship's coalesced last-reported
// stamp. A relationship can be purged while the batch that named its record
// is in flight, so first sight checks the relationship row still exists.
var managesLive = liveStamp{table: "manages_relationship_live", key: "relationship_id", at: "last_reported_at", owner: "manages_relationship"}
