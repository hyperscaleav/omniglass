package storage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BenchmarkResolveIdentityBindings measures what one ingest batch pays to
// resolve identities, and what the last-named stamp adds (#3563), with 3,000
// devices bound to one cloud and a batch naming all of them. "inside-window"
// is the steady state: every row was stamped a moment ago, so the stamp
// writes nothing. "cold" restamps all 3,000 each pass, the worst case. Like
// every benchmark in this package it asserts nothing and is inert under
// `make test`; run it with
//
//	go test ./internal/storage/ -run '^$' -bench BenchmarkResolveIdentityBindings -benchtime 20x -v
func BenchmarkResolveIdentityBindings(b *testing.B) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(b)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		b.Fatal(err)
	}
	all := scope.Set{All: true}
	product := storagetest.MintProduct(b, ctx, gw, "").Name
	cloud, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "ucc-cloud", ProductName: &product}, all, all, all, all, all)
	if err != nil {
		b.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `
		with dev as (
			insert into component (name, product_id) select 'dev-' || g, $2::uuid from generate_series(1, 3000) g returning id, name)
		insert into identity_binding (conduit_id, property_type_id, value, owner_kind, component_id)
		select $1::uuid, (select id from property_type where name = 'ucc-room-id'), name, 'component', id from dev`, cloud.ID, cloud.ProductID); err != nil {
		b.Fatal(err)
	}
	ids := make([]storage.IdentityKey, 3000)
	for i := range ids {
		ids[i] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("dev-%d", i+1)}
	}
	batch := map[string][]storage.IdentityKey{cloud.ID: ids}
	for _, cold := range []bool{false, true} {
		name := "inside-window"
		if cold {
			name = "cold"
		}
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if cold {
					b.StopTimer()
					if _, err := pool.Exec(ctx, `update identity_binding_live set last_named_at = last_named_at - interval '1 minute'`); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
				}
				if _, err := gw.ResolveIdentityBindings(ctx, batch); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
