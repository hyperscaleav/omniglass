package storage_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// secretFleet makes a fleet of components, each in a location of its own below
// hq, with one endpoint on outpost edge that holds hq's secret by its id (#820).
func secretFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	ctx, all := context.Background(), scope.Set{All: true}
	gw := db.Gateway(t, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "comm", SecretType: "snmp-community", OwnerKind: "location", OwnerName: strptr("hq"),
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into location (name, location_type, parent_id) select 'cost-' || n, l.location_type, l.id from location l, generate_series(1, $1::int) n where l.name = 'hq'`, items)
	db.Exec(t, `insert into component (name, product_id, location_id) select l.name, (select id from product limit 1), l.id from location l where l.name like 'cost-%'`)
	db.Exec(t, `insert into endpoint (name, component, transport, params, outpost_id, driver_id, inputs)
		select 'snmp', c.id, 'snmp', '{"target":"10.40.0.1:161"}', o.user_id, d.id, jsonb_build_object('host', '10.40.0.1', 'port', '161', 'community', s.id::text)
		from component c, outpost o, driver d, secret s where c.name like 'cost-%' and o.name = 'edge' and d.name = 'snmp-scalar' and s.name = 'comm'`)
	db.Exec(t, `insert into task (id, mode, endpoint_id, spec, enabled)
		select 't-' || e.id, 'poll', e.id, '{"driver":"snmp-scalar","schedule":{"every":"15s"}}', true from endpoint e where e.name = 'snmp'`)
	db.Exec(t, `analyze`)
	return gw
}

// Listing the endpoints of a fleet names the secret each one holds.
func TestQueryCostOfListingEndpointsWithTheirSecrets(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list a fleet's endpoints, each with the secret it holds",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := secretFleet(t, db, items)
			return func() error {
				got, err := gw.ListEndpoints(context.Background(), scope.Set{All: true})
				if err != nil {
					return err
				}
				for _, ep := range got {
					if len(ep.Secrets) != 1 || ep.Secrets[0].State != storage.EndpointSecretReady {
						return fmt.Errorf("endpoint %s holds %+v, want one ready secret", ep.ID, ep.Secrets)
					}
				}
				if len(got) != items {
					return fmt.Errorf("listed %d endpoints, want %d", len(got), items)
				}
				return nil
			}
		},
	})
}

// An outpost's worklist carries the secret each of its endpoints holds.
func TestQueryCostOfAWorklistWithSecrets(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read an outpost's worklist, every endpoint holding a secret",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := secretFleet(t, db, items)
			return func() error {
				wl, err := gw.OutpostWorklist(context.Background(), "edge")
				if err != nil {
					return err
				}
				sent := 0
				for _, task := range wl.Tasks {
					if task.Secrets["community"]["community"] == "public" {
						sent++
					}
				}
				if sent != items {
					return fmt.Errorf("%d tasks carry the secret, want %d", sent, items)
				}
				return nil
			}
		},
	})
}
