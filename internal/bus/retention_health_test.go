package bus

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// A whole retention pass over the real database deletes old health rows from
// property and none from health_transition, which keeps them for as long as
// their owner exists (#4170). The pass is the server's own, so a lane added to
// it later is held to this too.
func TestARetentionPassKeepsEveryHealthTransition(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "display-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("component: %v", err)
	}
	for range 5 {
		a, err := gw.RaiseAlarm(ctx, "", "display-1", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
		if err != nil {
			t.Fatalf("raise: %v", err)
		}
		if err := gw.ClearAlarm(ctx, "", "display-1", a.ID); err != nil {
			t.Fatalf("clear: %v", err)
		}
	}
	// Ten years old in both records, with the shortest window there is on
	// health's own type as well as the default one on the lane.
	for _, sql := range []string{
		`update property set ts = ts - interval '10 years' where component_id = '` + comp.ID + `'`,
		`update health_transition set ts = ts - interval '10 years'`,
		`update property_type set retention_days = 1 where name = 'health'`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	count := func(sql string) (n int) {
		t.Helper()
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	const kept = `select count(*) from health_transition`
	old := `select count(*) from property where component_id = '` + comp.ID + `' and property_type_id = (select id from property_type where name = 'health')`
	keptBefore, oldBefore := count(kept), count(old)
	if keptBefore < 10 || oldBefore < 10 {
		t.Fatalf("%d and %d rows to start with, want at least 10 in each", keptBefore, oldBefore)
	}
	rep, err := retentionPass(ctx, gw, time.Now(), sampleRetentionChunk, sampleRetentionMaxChunks, sampleRetentionTimeout)
	if err != nil {
		t.Fatalf("the pass: %v (%+v)", err, rep)
	}
	if n := count(old); n >= oldBefore {
		t.Fatalf("the pass left property's %d old health rows, so it proves nothing here (%+v)", n, rep)
	}
	if n := count(kept); n != keptBefore {
		t.Errorf("the pass left %d of %d rows in health_transition, want all of them", n, keptBefore)
	}
}
