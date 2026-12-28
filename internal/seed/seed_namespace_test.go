package seed_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
)

// officialTables enumerates every catalog carrying `official` from the live
// schema, so a catalog added later is held to the namespace rule without anyone
// listing it here (#1431).
func officialTables(t *testing.T, ctx context.Context, conn *pgx.Conn) []string {
	t.Helper()
	// A rule binding's official marks one the seed ships (#3252), overridden
	// but never deleted, on every rule kind's binding table (#3329); a binding
	// is no catalog row (it has no name), and its rule's namespace already
	// says whose the rule is.
	rows, err := conn.Query(ctx, `select table_name from information_schema.columns
		where table_schema = 'public' and column_name = 'official'
		  and table_name !~ '_rule_binding$' order by table_name`)
	if err != nil {
		t.Fatalf("list official tables: %v", err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect official tables: %v", err)
	}
	if len(tables) == 0 {
		t.Fatal("no table carries official: the enumeration is broken")
	}
	return tables
}

// TestEveryOfficialCatalogIsNamespacedAndTheSeedWritesOnlyOg holds the two
// halves of the namespace rule on every catalog the schema reports:
//
//   - the boot seed lands its rows in `builtin`, and nothing else is `builtin`;
//   - the seed never writes an operator's row. Every seeded row is turned into
//     an operator's (`local`, not official, a changed label where the table has
//     one), the seed runs again, and each of those rows must read back exactly
//     as the operator left it. Before #1431 the authoritative upsert took every
//     such row back.
func TestEveryOfficialCatalogIsNamespacedAndTheSeedWritesOnlyOg(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("storage.NewPG: %v", err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	tables := officialTables(t, ctx, conn)

	seeded := 0
	countOfficial := map[string]int{}
	// A reserved key an operator holds beside builtin's reaches neither row in the
	// signal catalogs (#1447), so a bare name of one reaches nothing.
	countReserved := map[string]int{}
	signal := map[string]bool{"metric_type": true, "property_type": true, "event_type": true}
	for _, table := range tables {
		id := pgx.Identifier{table}.Sanitize()
		var stray, unofficialBuiltin, n int
		if err := conn.QueryRow(ctx, `select
				count(*) filter (where official and namespace <> 'builtin'),
				count(*) filter (where namespace = 'builtin' and not official),
				count(*) filter (where official)
			from `+id).Scan(&stray, &unofficialBuiltin, &n); err != nil {
			t.Fatalf("%s: read namespaces (every official catalog needs a namespace column): %v", table, err)
		}
		if stray != 0 {
			t.Errorf("%s: %d seeded rows outside builtin", table, stray)
		}
		if unofficialBuiltin != 0 {
			t.Errorf("%s: %d builtin rows not official", table, unofficialBuiltin)
		}
		seeded += n
		countOfficial[table] = n
		if signal[table] {
			rows, err := conn.Query(ctx, `select name from `+id+` where official`)
			if err != nil {
				t.Fatalf("%s: read the shipped names: %v", table, err)
			}
			names, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatalf("%s: read the shipped names: %v", table, err)
			}
			for _, name := range names {
				if _, ok := writerclass.Reserved(name); ok {
					countReserved[table]++
				}
			}
		}
	}
	if seeded == 0 {
		t.Fatal("the seed shipped no official row: nothing was tested")
	}

	// Every seeded row becomes an operator's row holding the shipped name. The
	// seed's child rows (a product's declared-property contract) are snapshotted
	// too: they carry no `official` of their own, and a skipped parent must not
	// take its children's writes.
	before := map[string]map[string]string{}
	snapshotted := append(append([]string{}, tables...), "product_property")
	for _, table := range snapshotted {
		id := pgx.Identifier{table}.Sanitize()
		var hasLabel bool
		if err := conn.QueryRow(ctx, `select exists (select 1 from information_schema.columns
			where table_schema = 'public' and table_name = $1 and column_name = 'label')`, table).Scan(&hasLabel); err != nil {
			t.Fatalf("%s: probe label: %v", table, err)
		}
		switch table {
		case "product_property":
			if _, err := conn.Exec(ctx, `update product_property set required = not required`); err != nil {
				t.Fatalf("product_property: make the contract the operator's: %v", err)
			}
		default:
			set := `namespace = 'local', official = false`
			if hasLabel {
				set += `, label = 'Mine'`
			}
			if _, err := conn.Exec(ctx, `update `+id+` set `+set+` where official`); err != nil {
				t.Fatalf("%s: make the shipped rows an operator's: %v", table, err)
			}
		}
		rows, err := conn.Query(ctx, `select id::text, to_jsonb(t)::text from `+id+` t`)
		if err != nil {
			t.Fatalf("%s: snapshot: %v", table, err)
		}
		snap := map[string]string{}
		for rows.Next() {
			var rid, img string
			if err := rows.Scan(&rid, &img); err != nil {
				t.Fatalf("%s: scan snapshot: %v", table, err)
			}
			snap[rid] = img
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: snapshot rows: %v", table, err)
		}
		before[table] = snap
	}

	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("a release meeting the operator's rows must still boot: %v", err)
	}

	// The shipped rows are back in builtin beside the operator's (#1432), and a bare
	// name resolves to the operator's: local shadows builtin. A role refuses the
	// ambiguity instead, so its bare name resolves to nothing, as does a
	// reserved signal key (#1447); severity levels and service schedules keep one row per name
	// (overridden, never shadowed), so none is written.
	for _, table := range tables {
		id := pgx.Identifier{table}.Sanitize()
		var builtin, shadowedBuiltin int
		if err := conn.QueryRow(ctx, `select count(*) filter (where namespace = 'builtin'),
			count(*) filter (where namespace = 'builtin' and exists (
				select 1 from `+id+` l where l.namespace = 'local' and l.name = t.name))
			from `+id+` t`).Scan(&builtin, &shadowedBuiltin); err != nil {
			t.Fatalf("%s: count builtin rows: %v", table, err)
		}
		if table == "severity_level" || table == "service_schedule" {
			if builtin != 0 {
				t.Errorf("%s: %d builtin rows beside the operator's of the same names, want none", table, builtin)
			}
			continue
		}
		if builtin != shadowedBuiltin || builtin != countOfficial[table] {
			t.Errorf("%s: %d builtin rows (%d beside an operator's of the same name), want the %d shipped", table, builtin, shadowedBuiltin, countOfficial[table])
		}
		var reached, local int
		if err := conn.QueryRow(ctx, `select count(*), count(*) filter (where namespace = 'local') from `+table+`_in_effect()`).Scan(&reached, &local); err != nil {
			t.Fatalf("%s: read the search path: %v", table, err)
		}
		want := countOfficial[table] - countReserved[table]
		if table == "role" {
			want = 0
		}
		if reached != want || local != want {
			t.Errorf("%s: a bare name reaches %d rows (%d local), want %d, all the operator's", table, reached, local, want)
		}
	}

	for _, table := range snapshotted {
		id := pgx.Identifier{table}.Sanitize()
		for rid, img := range before[table] {
			var now string
			if err := conn.QueryRow(ctx, `select to_jsonb(t)::text from `+id+` t where id::text = $1`, rid).Scan(&now); err != nil {
				t.Errorf("%s: the operator's row %s is gone after the seed: %v", table, rid, err)
				continue
			}
			if now != img {
				t.Errorf("%s: the seed wrote the operator's row %s\nbefore: %s\nafter:  %s", table, rid, img, now)
			}
		}
	}
}

// TestTheSeedMirrorsTheReservedKeysIntoSQL holds reserved_key to the code's
// list (#1447): every name writerclass reserves is in it after a boot, and a
// name the code no longer reserves is gone after the next, so the search path
// never refuses a key the catalog would resolve.
func TestTheSeedMirrorsTheReservedKeysIntoSQL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("storage.NewPG: %v", err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	read := func() []string {
		t.Helper()
		rows, err := conn.Query(ctx, `select name from reserved_key`)
		if err != nil {
			t.Fatalf("read reserved_key: %v", err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("read reserved_key: %v", err)
		}
		// Sorted in Go, as ReservedNames is: the database's collation orders
		// a hyphen differently.
		slices.Sort(got)
		return got
	}
	want := writerclass.ReservedNames()

	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if got := read(); !slices.Equal(got, want) {
		t.Fatalf("reserved_key after a boot = %v, want writerclass.ReservedNames() %v", got, want)
	}

	// A name an earlier release reserved and this one does not.
	if _, err := conn.Exec(ctx, `insert into reserved_key (name) values ('retired-probe-key')`); err != nil {
		t.Fatalf("plant a retired reserved key: %v", err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	if got := read(); !slices.Equal(got, want) {
		t.Errorf("reserved_key after the next boot = %v, want the retired name gone and %v alone", got, want)
	}
}
