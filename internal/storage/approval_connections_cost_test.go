package storage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// proposingSwitch is a switch, sw, that proposes a component on each of items
// ports. Each is connected to it already with no port named, so each is a move.
func proposingSwitch(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	gw := db.Gateway(t)
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from (select 'sw' union all select 'n-' || g from generate_series(1, $1::int) g) x(n)`, items)
	db.Exec(t, networkLinksSQL(`from component c, component u where u.name = 'sw' and c.name like 'n-%'`))
	db.Exec(t, `insert into connection_proposal (from_component_id, from_port, to_component_id, kind, source, port_neighbors)
		select sw.id, 'new-' || c.name, c.id, 'network-link', 'switch-tables', 1 from component c, component sw where sw.name = 'sw' and c.name like 'n-%'`)
	db.Exec(t, `insert into location (name, location_type) select 'room', (select id from location_type limit 1)`)
	db.Exec(t, `update component set location_id = (select id from location where name = 'room') where name like 'n-%'`)
	db.Exec(t, `analyze`)
	return gw
}

// An admin opens Approvals with a stack of switches' worth of connections
// pending, each a move, and then one component's page (#4167). The whole list
// takes a fixed number of statements, and one component's looks up nothing for
// the rest.
func TestQueryCostOfListingProposedConnections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		f    storage.ApprovalFilter
		// update is the caller's update grant, given the ids of the location and
		// the switch; nil for everything.
		update func(room, sw string) scope.Set
		want   func(items int) int
	}{
		{"list the connections a switch proposes", storage.ApprovalFilter{Kind: storage.ApprovalProposedConnection, Upstream: "sw"}, nil, func(items int) int { return min(items, storage.ApprovalsMost) }},
		{"list the connections proposed for one component", storage.ApprovalFilter{Component: "n-1"}, nil, func(int) int { return 1 }},
		{"list the connections proposed at one location", storage.ApprovalFilter{Location: "room"}, nil, func(items int) int { return min(items, storage.ApprovalsMost) }},
		{"list the connections proposed to someone who edits one location", storage.ApprovalFilter{}, func(room, _ string) scope.Set { return scope.Set{LocationIDs: []string{room}} }, func(items int) int { return min(items, storage.ApprovalsMost) }},
		{"list the connections proposed to someone whose grant leaves the switch out", storage.ApprovalFilter{}, func(_, sw string) scope.Set {
			return scope.Set{IDs: []string{sw}, ExcludeRootIDs: []string{sw}}
		}, func(int) int { return 0 }},
	} {
		querycost.Check(t, querycost.Path{
			Name: c.name,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				gw := proposingSwitch(t, db, items)
				sc := storagetest.EveryApprovalRight()
				if c.update != nil {
					var room, sw string
					if err := db.Conn.QueryRow(context.Background(), `select l.id::text, c.id::text from location l, component c where l.name = 'room' and c.name = 'sw'`).Scan(&room, &sw); err != nil {
						t.Fatal(err)
					}
					sc.ComponentUpdate = c.update(room, sw)
				}
				return func() error {
					got, err := gw.ListApprovals(context.Background(), c.f, sc)
					if err == nil && (len(got) != c.want(items) || len(got) > 0 && len(got[0].Connection.Ends) != 1) {
						err = fmt.Errorf("%d items listed, want %d, each a move", len(got), c.want(items))
					}
					return err
				}
			},
		})
	}
}

// Approving every connection a switch proposes decides each in its own
// transaction (#4167), so its statements run once per item. None may read every
// other proposal or connection to decide one.
func TestQueryCostOfApprovingASwitchesConnections(t *testing.T) {
	t.Parallel()
	own := "each item is decided in its own transaction, so one refused leaves the rest to go through, and each reads only its own proposal and the connections of its two ends"
	ports := "after each commit, the rules that read which ports are in use run on the switch, as they do after a connection made by hand"
	querycost.Check(t, querycost.Path{
		Name:         "approve every connection a switch proposes",
		LocksPerItem: "each item takes its source's lock, the lock of what the link carries and its own rows, in its own transaction",
		PerItem: map[string]string{
			"advisory_xact_lock(hashtextextended(":                   own,
			"select source from connection_proposal":                 own,
			"from connection_proposal p":                             own,
			"update connection_proposal":                             own,
			"with recursive up":                                      own,
			"select c.id::text from connection_relationship":         own,
			"select r.id::text as rel_id":                            own,
			"delete from connection_claim":                           own,
			"delete from connection_edge":                            own,
			"insert into connection_claim":                           own,
			"insert into connection_edge":                            own,
			"insert into connection_relationship":                    own,
			"update connection_relationship":                         own,
			"insert into audit_log":                                  own,
			"begin":                                                  own,
			"commit":                                                 own,
			"from component_event_rule where enabled and sample_key": ports,
			"description, sample_key, sample_lane, fire_criteria":    ports,
			"array(select distinct d.provider_port":                  ports,
		},
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := proposingSwitch(t, db, items)
			sc := storagetest.EveryApprovalRight()
			listed, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: storage.ApprovalProposedConnection}, sc)
			if err != nil {
				t.Fatal(err)
			}
			ds := make([]storage.ApprovalDecision, len(listed))
			for i, a := range listed {
				ds[i].ID = a.ID
			}
			return func() error {
				res, err := gw.ApproveApprovals(ctx, "", ds, sc)
				for _, r := range res {
					if err == nil && r.Err != nil {
						err = r.Err
					}
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var live, ended int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where ended_at is null and from_port like 'new-%'), count(*) filter (where ended_at is not null)
				from connection_relationship`).Scan(&live, &ended); err != nil {
				t.Fatal(err)
			}
			if want := min(items, storage.ApprovalsMost); live != want || ended != want {
				t.Errorf("%d made and %d ended, want %d of each", live, ended, want)
			}
		},
	})
}
