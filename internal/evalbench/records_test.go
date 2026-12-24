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

// TestTheRecordsFleetLinksItsRecords makes the records fleet's links as a run
// does, then ends the ones a smaller share leaves out. The bench is a caller
// like any other: a link takes edit and command rights on both ends (#3889), so
// a right it does not hold stops every run with -records before it measures.
func TestTheRecordsFleetLinksItsRecords(t *testing.T) {
	t.Parallel()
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
	var series []Series
	for _, name := range []string{"codec-1", "codec-2", "codec-3", "codec-4"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		series = append(series, Series{Owner: c.ID, Writer: WriterPush})
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for _, c := range []struct {
		name                  string
		share, unlinked       float64
		records, live, linked int
	}{
		{"every record", 1, 0, 4, 4, 4},
		{"again, on a fleet that has them", 1, 0, 4, 4, 4},
		{"half of them", 0.5, 0, 2, 2, 2},
		{"half of them, one linked", 0.5, 0.5, 2, 1, 1},
	} {
		fleet := &Fleet{Series: series}
		if err := seedRecords(ctx, dsn, fleet, c.share, c.unlinked); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		linked := 0
		for _, r := range fleet.Records {
			if r.ID == "" {
				t.Errorf("%s: a record with no row: %+v", c.name, r)
			}
			if r.Relationship != "" {
				linked++
			}
		}
		var live int
		if err := conn.QueryRow(ctx, `select count(*) from manages_relationship where ended_at is null`).Scan(&live); err != nil {
			t.Fatal(err)
		}
		if len(fleet.Records) != c.records || linked != c.linked || live != c.live {
			t.Errorf("%s: %d records, %d linked, %d live links; want %d, %d, %d", c.name, len(fleet.Records), linked, live, c.records, c.linked, c.live)
		}
	}
}
