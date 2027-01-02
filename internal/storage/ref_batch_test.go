package storage

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// TestRefIDsManyMatchesLoadByRef (#3306): many references resolved at once
// name exactly the rows each names on its own, in every spelling.
func TestRefIDsManyMatchesLoadByRef(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	pool, ctx := batchPathPool(t), context.Background()
	fx := buildBatchPathFixture(t, pool)
	for _, sql := range []string{
		`insert into system (name) values ('wing'), ('bay')`,
		`insert into membership_relationship (downstream_system_id, upstream_system_id, by)
			select o.id, i.id, 'hand' from system o, system i where (o.name, i.name) in (('av', 'wing'), ('wing', 'bay'))`,
		`insert into system (name, location_id) select 'av', id from location where name = 'boi'`,
		`insert into system (name) values ('av')`,
		`insert into location (name, location_type, parent_id) select 'floor', location_type, id from location where name in ('boi', '17c')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	refs := []string{
		"", "av", "wing", "nowhere", "boi", "17c", "floor", "Not A Name",
		fx.av, strings.ToUpper(fx.av), fx.boi, strings.ToUpper(fx.c17), "00000000-0000-0000-0000-000000000000",
		"boi.17c", "boi.17c.415a", "boi.17c.nowhere", "boi.nowhere.415a", "nowhere.17c", "17c.415a", "boi.floor", "boi.17c.floor",
		"boi.17c.$sys.av", "boi.$sys.av", "$sys.av", "$sys.bay", "$sys.spare-sys", "$sys.wing", "boi.17c.$sys.av.wing", "boi.17c.$sys.av.wing.bay",
		"boi.17c.$sys.av.bay", "boi.$sys.av.wing", "boi.nowhere.$sys.av", "boi.17c.$comp.av", "boi.17c.415a.$comp.dsp-1",
		"boi.17c.$sys.av.$slot.screen", "boi..17c", "$sys", "boi.$loc.17c", "boi.$sys.av.$comp",
	}
	named := 0
	check := func(tbl scopeTable, one func(ref string) []string) {
		many, err := refIDsMany(ctx, pool, tbl, append(refs, refs...))
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range refs {
			want := one(ref)
			named += len(want)
			if got := many[ref]; len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
				t.Errorf("%s %q names %v among many and %v alone", tbl, ref, got, want)
			}
		}
	}
	check(systemTable, func(ref string) []string { return loadedIDs(ctx, t, pool, systemConfig, ref) })
	check(locationTable, func(ref string) []string { return loadedIDs(ctx, t, pool, locationConfig, ref) })
	if named < 20 {
		t.Errorf("the references name %d rows in all, too few to compare", named)
	}
}

// loadedIDs is the ids loadByRef finds, none when it refuses the reference.
func loadedIDs[T any](ctx context.Context, t *testing.T, q querier, cfg scopedConfig[T], ref string) []string {
	t.Helper()
	rows, err := loadByRef(ctx, q, cfg, ref)
	if err != nil {
		return nil
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, cfg.idOf(r))
	}
	return ids
}
