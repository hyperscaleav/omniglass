package storage_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The move of proposed connections into Approvals (#4167).
const connectionProposalVersion = "20261229235947"

// oldProposals fills the old table as the old server did: the bar pending on
// ge1, the camera dismissed on ge2, the panel accepted on ge3, and a power
// proposal dismissed on outlet 4.
func oldProposals(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	for _, p := range [][5]string{{"bar-r", "path", "", "ge1", "open"}, {"cam-r", "path", "", "ge2", "dismissed"},
		{"tp-r", "path", "", "ge3", "accepted"}, {"tp-r", "power", "4", "", "dismissed"}} {
		mustExec(t, conn, `insert into dependency_proposal (component_id, upstream_id, kind, outlet, port, source, evidence, state, proposed_at, observed_at, decided_at, decided_by)
			select c.id, s.id, $2, $3, $4, 'switch-tables', jsonb_build_array(jsonb_build_object('table', 'lldpRemTable', 'value', $1::text)), $5,
				'2026-12-01T10:00:00Z', '2026-12-02T10:00:00Z',
				case when $5 <> 'open' then timestamptz '2026-12-03T10:00:00Z' end, case when $5 <> 'open' then c.id end
			from component c, component s where c.name = $1 and s.name = 'sw-r'`, p[0], p[1], p[2], p[3], p[4])
	}
}

// Every proposal keeps its id, its evidence, its times and what was decided,
// up and back down again.
func TestProposalsMoveWithWhatWasDecided(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	if err := migrate.RollbackBelow(r.dsn, connectionProposalVersion); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	conn := connectDSN(t, r.dsn)
	oldProposals(t, conn)
	old := func() []string {
		return textRows(t, conn, `select to_jsonb(p)::text from dependency_proposal p order by id`)
	}
	before := old()
	if len(before) != 4 {
		t.Fatalf("%d old proposals, want 4", len(before))
	}
	ids := textRows(t, conn, `select id::text from dependency_proposal order by id`)
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	same(t, "the proposals moved", textRows(t, conn, `select concat_ws(' ', s.name, p.from_port, c.name, p.kind, p.state, p.source, p.evidence->0->>'value',
			to_char(p.proposed_at at time zone 'utc', 'DD'), to_char(p.observed_at at time zone 'utc', 'DD'), coalesce(to_char(p.decided_at at time zone 'utc', 'DD'), '-'), p.decided_by = c.id)
		from connection_proposal p join component c on c.id = p.to_component_id join component s on s.id = p.from_component_id order by p.id`),
		"sw-r ge1 bar-r network-link pending switch-tables bar-r 01 02 -",
		"sw-r ge2 cam-r network-link rejected switch-tables cam-r 01 02 03 t",
		"sw-r ge3 tp-r network-link approved switch-tables tp-r 01 02 03 t",
		"sw-r 4 tp-r power-cord rejected switch-tables tp-r 01 02 03 t")
	same(t, "their ids", textRows(t, conn, `select id::text from connection_proposal order by id`), ids...)
	same(t, "the old table", textRows(t, conn, `select coalesce(to_regclass('public.dependency_proposal')::text, 'gone')`), "gone")

	if err := migrate.RollbackBelow(r.dsn, connectionProposalVersion); err != nil {
		t.Fatalf("migrate down again: %v", err)
	}
	same(t, "the old table once down", old(), before...)
}

// What was pending before the upgrade is pending in Approvals after it, and
// what was dismissed is not proposed again, though the switch still sees both.
func TestADismissalBeforeTheUpgradeHoldsAfterIt(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	if err := migrate.RollbackBelow(r.dsn, connectionProposalVersion); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	oldProposals(t, connectDSN(t, r.dsn))
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	for range 2 {
		if n := r.discover(t); n.Opened != 0 {
			t.Fatalf("the pass after the upgrade = %+v, want nothing new", n)
		}
		same(t, "pending", proposed(r.pending(t, allApprovalScopes())), "bar-r@ge1")
	}
	// The panel's proposal was accepted, and its connection has ended since. The
	// switch still sees it, so it is proposed again.
	r.neighbors(t, map[string]string{"3": "tp-r"})
	r.discover(t)
	same(t, "pending once the panel is seen", proposed(r.pending(t, allApprovalScopes())), "tp-r@ge3")
	res := r.decide(t, true, allApprovalScopes(), r.pending(t, allApprovalScopes())...)
	if res[0].Err != nil {
		t.Fatalf("approve: %v", res[0].Err)
	}
	if ups := r.feeds(t, "tp-r"); len(ups) != 1 || ups[0].UpstreamInstance != "ge3" || ups[0].Kind != connection.KindNetworkLink {
		t.Fatalf("the panel's connections = %+v, want ge3", ups)
	}
	// The dismissed one can still be made by hand.
	if _, err := storagetest.Connect(t.Context(), r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, allApprovalScopes().ComponentRead); err != nil {
		t.Fatal(err)
	}
}
