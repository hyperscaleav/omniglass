package evalbench

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The records fleet (#3820): a platform service reports most of the fleet's
// components as its records, the way a meeting-room cloud reports every room
// codec it runs. Each such component has a manages relationship from the
// service, keyed by a record field, and the stream lands its collected keys
// as the service's report about the record, not as the component's own. So
// the run measures what a record's values cost to land and to evaluate, not
// only what the feature costs a fleet with no records.

// recordServiceName is the platform service the records fleet adds.
const recordServiceName = "evalbench-cloud"

// recordKey is the record field the service's relationships are keyed by.
const recordKey = "ucc-room-id"

// BenchRecord is one component the service reports as a record: the service,
// the record's key (its id) and value (the component's own id, which is
// unique) and the relationship that links the record to the component.
type BenchRecord struct {
	Service, ServiceName, KeyID, Value, Relationship string
	// ID is the record's row, and Relationship is empty for a record nothing
	// is linked to (Config.Unlinked).
	ID string
}

// pickRecordOwners is the components the service reports as records: the
// first share of those with a collected key, in id order, so one fleet and
// one share always pick the same ones. Pure.
func pickRecordOwners(series []Series, share float64) []string {
	var owners []string
	for _, s := range series {
		if s.Writer == WriterPush {
			owners = append(owners, s.Owner)
		}
	}
	slices.Sort(owners)
	owners = slices.Compact(owners)
	n := int(math.Ceil(min(max(share, 0), 1) * float64(len(owners))))
	return owners[:n]
}

// seedRecords adds the platform service to the fleet at dsn and a manages
// relationship from it to each component pickRecordOwners picks, once (a
// fleet that has them is reused), and puts each on fleet.Records.
func seedRecords(ctx context.Context, dsn string, fleet *Fleet, share, unlinked float64) error {
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return err
	}
	defer gw.Close()
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	var service string
	err = conn.QueryRow(ctx, `select id::text from component where name = $1`, recordServiceName).Scan(&service)
	if err == pgx.ErrNoRows {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: recordServiceName}, all, all, all, all, all)
		if err != nil {
			return fmt.Errorf("evalbench: the records fleet's service: %w", err)
		}
		service = c.ID
	} else if err != nil {
		return fmt.Errorf("evalbench: the records fleet's service: %w", err)
	}
	var keyID string
	if err := conn.QueryRow(ctx, `select id::text from property_type_in_effect() where name = $1`, recordKey).Scan(&keyID); err != nil {
		return fmt.Errorf("evalbench: the records fleet's key: %w", err)
	}
	have := map[string]string{}
	rows, err := conn.Query(ctx, `select downstream_component_id::text, id::text from manages_relationship
		where upstream_component_id = $1::uuid and ended_at is null and downstream_component_id is not null`, service)
	if err != nil {
		return fmt.Errorf("evalbench: the records fleet's relationships: %w", err)
	}
	for rows.Next() {
		var comp, rel string
		if err := rows.Scan(&comp, &rel); err != nil {
			rows.Close()
			return err
		}
		have[comp] = rel
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	fleet.Records = map[string]BenchRecord{}
	picked := pickRecordOwners(fleet.Series, share)
	loose := int(math.Ceil(min(max(unlinked, 0), 1) * float64(len(picked))))
	for i, owner := range picked {
		rel, ok := have[owner]
		if i < loose {
			rel, ok = "", true
		}
		if !ok {
			r, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: service, DownstreamKind: "component",
				Downstream: owner, Key: recordKey, Value: owner, By: "seed"}, sc)
			if err != nil {
				return fmt.Errorf("evalbench: link record %s: %w", owner, err)
			}
			rel = r.ID
		}
		var row string
		if err := conn.QueryRow(ctx, `insert into service_record (service_id, key_id, value) values ($1::uuid, $2::uuid, $3)
			on conflict (service_id, key_id, value) do update set heard_at = now() returning id::text`, service, keyID, owner).Scan(&row); err != nil {
			return fmt.Errorf("evalbench: record %s: %w", owner, err)
		}
		fleet.Records[owner] = BenchRecord{ID: row, Service: service, ServiceName: recordServiceName, KeyID: keyID, Value: owner, Relationship: rel}
	}
	// The fleet's database is reused from run to run, so a run with a smaller
	// share ends the links an earlier, larger one made: the fleet linked is
	// the one the report names.
	for _, comp := range staleRecordLinks(have, fleet.Records) {
		if err := gw.EndRelationship(ctx, "", have[comp], sc); err != nil {
			return fmt.Errorf("evalbench: end the record link of %s: %w", comp, err)
		}
	}
	return nil
}

// staleRecordLinks is the components a live link names (have, component to
// relationship) that this run's records (want, by component) do not, sorted.
// Pure.
func staleRecordLinks(have map[string]string, want map[string]BenchRecord) []string {
	var out []string
	for comp := range have {
		if rec, ok := want[comp]; !ok || rec.Relationship == "" {
			out = append(out, comp)
		}
	}
	slices.Sort(out)
	return out
}
