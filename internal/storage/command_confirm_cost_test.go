package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// landInputsPath is one outpost's tick over items switchers, each read
// unchanged at an input a command type sets, and each with ten commands it
// finished before: what every tick pays to find which commands its readings
// confirm (#4335). With waiting, one switcher has a command waiting too.
func landInputsPath(name string, waiting bool) querycost.Path {
	return querycost.Path{
		Name:      name,
		LocksUpTo: landingLocks,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'switcher-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into command (command_type_id, owner_kind, component_id, status, ts, executed_at, settled_at)
				select (select id from command_type where name = 'set-input'), 'component', c.id, 'settled',
					now() - interval '1 day', now() - interval '1 day', now() - interval '1 day'
				from component c cross join generate_series(1, 10) where c.name like 'switcher-%'`)
			rows, err := db.Conn.Query(ctx, `select id::text from component where name like 'switcher-%'`)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
			rows.Close()
			land := func(batch string) error {
				b := storage.IngestBatch{BatchID: batch}
				for _, id := range ids {
					b.Groups = append(b.Groups, storage.IngestGroup{Writer: storage.OutpostWriter(id, "tcp"),
						Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: id, Key: "video-input", Value: "hdmi1", Source: "tcp", TS: time.Now().UTC()}}})
				}
				res, err := gw.LandBatch(ctx, b)
				if err == nil && len(res.Refused) > 0 {
					err = fmt.Errorf("%d groups refused: %+v", len(res.Refused), res.Refused[0])
				}
				return err
			}
			// The first tick makes the series, so the one measured is an
			// ordinary later one.
			if err := land("first"); err != nil {
				t.Fatal(err)
			}
			if waiting {
				db.Exec(t, `insert into command (command_type_id, owner_kind, component_id, instance, executed_at)
					values ((select id from command_type where name = 'set-input'), 'component', $1::uuid, '', now())`, ids[0])
				db.Exec(t, `insert into property (owner_kind, component_id, property_type_id, instance, value, provenance, source, command_id)
					select 'component', c.component_id, (select id from property_type where name = 'video-input'), '', '"hdmi1"'::jsonb, 'intended', '', c.id
					from command c where c.status = 'issued'`)
			}
			db.Exec(t, `analyze`)
			return func() error { return land("second") }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var issued, settled int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where status = 'issued'), count(*) filter (where status = 'settled') from command`).Scan(&issued, &settled); err != nil {
				t.Fatal(err)
			}
			want := 10 * items
			if waiting {
				want++
			}
			if issued != 0 || settled != want {
				t.Errorf("%d commands issued and %d settled, want none and %d", issued, settled, want)
			}
		},
	}
}

func TestQueryCostOfLandingReadingsNoCommandWaitsFor(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landInputsPath("land a tick of unchanged inputs, no command waiting", false))
}

func TestQueryCostOfLandingTheReadingACommandWaitsFor(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landInputsPath("land a tick of unchanged inputs, one command waiting", true))
}
