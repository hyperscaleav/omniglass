package storage_test

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// standardConnectionsVersion is the migration that gave a claim its system.
const standardConnectionsVersion = "20261231132215"

// An install that already has connections keeps every one, its claims and its
// derived rows, and the upgrade can be run back and again.
func TestConnectionsSurviveTheStandardsUpgrade(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "pdu-1", "codec-1", "panel-1")
	for _, c := range []struct{ from, port, kind, to string }{
		{"pdu-1", "1", connection.KindPowerCord, "codec-1"},
		{"codec-1", "ge1", connection.KindNetworkLink, "panel-1"},
	} {
		if err := r.create(c.to, storagetest.Link{Upstream: c.from, Kind: c.kind, Port: c.port}); err != nil {
			t.Fatalf("connect: %v", err)
		}
	}
	mustExec(t, r.conn, `insert into connection_claim (connection_id, source) select id, 'proposal' from connection_relationship where kind = 'power-cord'`)
	image := func() []string {
		var out []string
		out = append(out, textRows(t, r.conn, `select id::text || ' ' || kind || ' ' || coalesce(from_port, '') || ' ' || created_at from connection_relationship order by 1`)...)
		out = append(out, textRows(t, r.conn, `select connection_id::text || ' ' || source || ' ' || created_at from connection_claim order by 1`)...)
		out = append(out, textRows(t, r.conn, `select connection_id::text || ' ' || protocol from connection_edge order by 1`)...)
		out = append(out, textRows(t, r.conn, `select relationship_id::text || ' ' || change from relationship_history order by 1`)...)
		return out
	}
	before := image()
	if err := migrate.RollbackBelow(r.dsn, standardConnectionsVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if got := image(); !slices.Equal(got, before) {
		t.Fatalf("below the upgrade = %v, want %v", got, before)
	}
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got := image(); !slices.Equal(got, before) {
		t.Errorf("after the upgrade = %v, want %v", got, before)
	}
	checkEdges(t, r.conn)
}
