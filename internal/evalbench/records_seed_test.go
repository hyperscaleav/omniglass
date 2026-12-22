package evalbench

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The records fleet's database is reused from run to run. A run with a
// smaller share than the one before leaves only its own share linked, so the
// fleet it measures is the one its report names (#3820).
func TestASmallerRecordShareEndsTheEarlierRunsLinks(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	fleet := &Fleet{}
	for _, name := range []string{"rec-a", "rec-b", "rec-c", "rec-d"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		fleet.Series = append(fleet.Series, Series{Owner: c.ID, Writer: WriterPush})
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	live := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from manages_relationship r join component s on s.id = r.upstream_component_id
			where s.name = $1 and r.ended_at is null`, recordServiceName).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range []struct {
		share float64
		want  int
	}{{1, 4}, {0.5, 2}, {1, 4}} {
		if err := seedRecords(ctx, dsn, fleet, c.share); err != nil {
			t.Fatal(err)
		}
		if n := live(); n != c.want || len(fleet.Records) != c.want {
			t.Errorf("share %v: %d live links and %d records, want %d of each", c.share, n, len(fleet.Records), c.want)
		}
	}
}
