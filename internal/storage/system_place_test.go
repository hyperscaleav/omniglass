package storage_test

import (
	"context"
	"maps"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Asking each location which systems are at it, and each system where it is,
// give one answer: the first is what a location's health counts, the second
// what every other page shows (#4061). The fleet holds a chain deeper than the
// rule looks, systems with a location of their own part way down one, and one
// placed nowhere.
func TestSystemsAtALocationMatchWhereEachSystemIs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for _, sql := range []string{
		`insert into location (name, location_type) select 'l' || n, (select id from location_type limit 1) from generate_series(0, 2) n`,
		// Three chains of 70: from l0, from l1 with every seventh at l2, and
		// from nowhere with one at l0 half way down.
		`insert into system (name) select c || '-0' from unnest(array['a', 'b', 'c']) c`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1; n < 70; n++ {
		if _, err := conn.Exec(ctx, `insert into system (name, parent_id)
			select c || '-' || $1::text, s.id from unnest(array['a', 'b', 'c']) c join system s on s.name = c || '-' || ($1::int - 1)::text`, n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, `update system s set location_id = l.id from location l where l.name = case
			when s.name in ('a-0', 'c-35') then 'l0' when s.name = 'b-0' then 'l1'
			when s.name like 'b-%' and split_part(s.name, '-', 2)::int % 7 = 0 then 'l2' end`); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{}
	rows, err := conn.Query(ctx, `select id::text, system_place(id)::text from system where system_place(id) is not null`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		want[id] = at
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) != 64+70+35 {
		t.Fatalf("%d systems have a place, want 64 of the first chain, all 70 of the second and 35 of the third", len(want))
	}
	var locations []string
	if err := conn.QueryRow(ctx, `select array_agg(id::text) from location`).Scan(&locations); err != nil {
		t.Fatal(err)
	}
	got, err := gw.ExportSystemsAt(ctx, locations)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("the locations hold %d systems, the systems say %d, or at other locations", len(got), len(want))
	}
}
