package storage_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// typedValueAuthorVersion is the migration that records who typed a value and
// whether a link a match made is trusted (#3889).
const typedValueAuthorVersion = "20261222201857"

// The links a match made before #3889 stay, and none is trusted: nothing kept
// says who typed a value, or whether one was read or pushed. A command through
// such a link also needs the platform, as it did before, until the thing's own
// outpost reads the value again, though the reading says what the last did.
func TestTheMatchLinksMadeBeforeTheTypistWasKeptAreTrustedOnceReadAgain(t *testing.T) {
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
	gw, err = storage.NewPG(ctx, dsn)
	r.must(err)
	t.Cleanup(gw.Close)
	r.gw = gw
	for _, d := range []string{"d-r", "d-t"} {
		if r.trusted("cloud", d) {
			t.Errorf("the link of %s is trusted after the migration, with nothing to say what it stands on", d)
		}
	}
	if n := r.count(`select count(*) from match_value where declared_by is not null`); n != 0 {
		t.Errorf("%d typed values name a typist the database never recorded", n)
	}

	// A pass looks at both while nothing has been read again: both stay.
	_, err = r.conn.Exec(r.ctx, `insert into match_due default values`)
	r.must(err)
	r.match()
	r.wantLink("looked at again", "cloud", "d-r", "reports by match")
	r.wantLink("looked at again", "cloud", "d-t", "typed by match")

	r.says("reports", "serial-number", "SN-R")
	r.match()
	r.wantTrusted("read again", "cloud", "d-r", true)
	r.wantTrusted("still only typed", "cloud", "d-t", false)
}
