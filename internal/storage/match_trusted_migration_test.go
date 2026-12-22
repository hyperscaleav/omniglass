package storage_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
)

// typedValueAuthorVersion is the migration that records who typed a value and
// whether a link a match made is trusted (#3889).
const typedValueAuthorVersion = "20261222201857"

// The links a match made before #3889 keep what they did, with one gate: a
// link that stands on a typed value, whose typist was never recorded, is not
// trusted, so a command through it also needs the platform. One that stands
// on a value the component reports itself is trusted.
func TestTheMatchLinksMadeBeforeTheTypistWasKeptAreTrustedOnlyOnTheThingsOwnWord(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	// The match rig on a clock that runs: a stopped clock shadows the time
	// functions in a schema of its own, which the migration tool does not
	// look past.
	gw, ctx, dsn := platformGatewayDSN(t)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &matchRig{heardRig: &heardRig{t: t, ctx: ctx, dsn: dsn, gw: gw, conn: conn, ids: map[string]string{}}}
	r.product("platform", matchingSpec)
	r.at("cloud", "platform", "")
	r.at("reports", "", "")
	r.at("typed", "", "")
	r.says("reports", "serial-number", "SN-R")
	r.typed("typed", "serial-number", "SN-T")
	r.hears("cloud", "ucc-device-id", "d-r", "serial-number=SN-R")
	r.hears("cloud", "ucc-device-id", "d-t", "serial-number=SN-T")
	r.match()
	r.wantLink("reported", "cloud", "d-r", "reports by match")
	r.wantLink("typed", "cloud", "d-t", "typed by match")

	gw.Close()
	if err := migrate.RollbackBelow(r.dsn, typedValueAuthorVersion); err != nil {
		t.Fatalf("roll back below the typist: %v", err)
	}
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if !r.trusted("cloud", "d-r") {
		t.Error("the link the codec's own value made is not trusted after the migration")
	}
	if r.trusted("cloud", "d-t") {
		t.Error("the link a typed value made is trusted after the migration, with its typist unknown")
	}
	if n := r.count(`select count(*) from match_value where declared_by is not null`); n != 0 {
		t.Errorf("%d typed values name a typist the database never recorded", n)
	}
}
