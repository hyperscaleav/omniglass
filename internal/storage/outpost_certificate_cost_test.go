package storage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// certifiedFleet is that many outposts, each with its enrollment token and a
// certificate.
func certifiedFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	gw := db.Gateway(t)
	db.Exec(t, `with u as (insert into users (kind) select 'machine' from generate_series(1, $1::int) returning id)
		insert into outpost (user_id, name) select id, 'edge-' || row_number() over () from u`, items)
	db.Exec(t, `insert into credential (user_id, kind, secret_hash, prefix) select user_id, 'bearer', sha256(('token-' || name)::bytea), name from outpost`)
	db.Exec(t, `insert into credential (user_id, kind, secret_hash, prefix) select user_id, 'certificate', sha256(name::bytea), name from outpost`)
	db.Exec(t, `analyze`)
	return gw
}

// Each server reads every outpost's key every 15 seconds, to cut the
// connections whose certificate has ended (#1250).
func TestQueryCostOfReadingEveryOutpostsKey(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read every outpost's key",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := certifiedFleet(t, db, items)
			return func() error {
				keys, err := gw.OutpostKeys(context.Background())
				if err == nil && len(keys) != items {
					err = fmt.Errorf("read %d keys, want %d", len(keys), items)
				}
				return err
			}
		},
	})
}

// A sign-in checks one outpost's key, among a fleet's.
func TestQueryCostOfCheckingOneOutpostsKey(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check one outpost's key at sign-in",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := certifiedFleet(t, db, items)
			return func() error {
				ok, err := gw.OutpostKeyHolds(context.Background(), "edge-1", hashHex("edge-1"))
				if err == nil && !ok {
					err = fmt.Errorf("the outpost's own key does not hold")
				}
				return err
			}
		},
	})
}
