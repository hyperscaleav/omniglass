package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A second kind plugs into the inbox with a table, one more SELECT in the
// approval_item view and one registry entry, and the list, the decisions and
// the first kind need no change (#3754). The kind here is made up for the
// test and is not shipped.
func TestASecondKindPlugsIntoTheInbox(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1", "other")
	mustExec(t, f.conn, `create table fake_note (
		id uuid default uuidv7() primary key, component_id uuid not null references component(id) on delete cascade,
		state text default 'waiting' not null, proposed_at timestamptz default now() not null, decided_at timestamptz, decided_by uuid)`)
	var def string
	if err := f.conn.QueryRow(f.ctx, `select pg_get_viewdef('public.approval_item'::regclass)`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.conn, `create or replace view approval_item as `+strings.TrimSuffix(strings.TrimSpace(def), ";")+`
		union all select n.id, 'fake_note'::text, n.state, n.component_id, null::uuid, null::uuid, null::uuid, n.proposed_at, n.decided_at, n.decided_by from fake_note n`)
	var note string
	if err := f.conn.QueryRow(f.ctx, `insert into fake_note (component_id) select id from component where name = 'other' returning id::text`).Scan(&note); err != nil {
		t.Fatal(err)
	}
	proposal := f.propose(t, join("connection", "up-1", "ge1", "down-1"))

	decide := func(state string) func(context.Context, pgx.Tx, string, string) (*storage.ApprovalDone, error) {
		return func(ctx context.Context, tx pgx.Tx, actorID, id string) (*storage.ApprovalDone, error) {
			if _, err := tx.Exec(ctx, `update fake_note set state = $2, decided_at = now() where id = $1`, id, state); err != nil {
				return nil, err
			}
			return &storage.ApprovalDone{}, nil
		}
	}
	f.gw.AddApprovalKindForTest("fake_note", storage.TestApprovalKind{
		Load: func(ctx context.Context, ids []string) (map[string]storage.ApprovalDetail, error) {
			out := map[string]storage.ApprovalDetail{}
			for _, id := range ids {
				out[id] = storage.ApprovalDetail{Summary: "Read the note about other", Permission: "component:read",
					Subjects: []storage.ApprovalSubject{{Role: "subject", Kind: "component", ID: f.rooms["other"], Name: "other"}},
					Requires: []storage.ApprovalRequirement{{Permission: "component:read", Held: true}}}
			}
			return out, nil
		},
		Approve: decide("approved"),
		Reject:  decide("rejected"),
	})

	l, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{}, inbox(allRelScopes()))
	if err != nil || len(l.Items) != 2 || l.Waiting != 2 {
		t.Fatalf("list = %+v, %v; want both kinds in one list", l, err)
	}
	kinds := map[string]storage.ApprovalItem{}
	for _, it := range l.Items {
		kinds[it.Kind] = it
	}
	if n := kinds["fake_note"]; n.ID != note || n.Summary != "Read the note about other" || !n.CanApprove || n.Relationship != nil {
		t.Errorf("the made-up item = %+v", n)
	}
	if p := kinds[storage.ApprovalKindRelationshipProposal]; p.ID != proposal || p.Relationship == nil || !p.CanApprove {
		t.Errorf("the first kind's item = %+v, want it as before", p)
	}
	if only, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{Kind: "fake_note"}, inbox(allRelScopes())); err != nil || len(only.Items) != 1 {
		t.Errorf("filtered to the made-up kind = %+v, %v", only, err)
	}
	// A caller who cannot read the component it is about does not see it.
	none := inbox(storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["up-1"], f.rooms["down-1"]}}})
	if got, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{}, none); err != nil || len(got.Items) != 1 || got.Items[0].Kind != storage.ApprovalKindRelationshipProposal {
		t.Errorf("a caller who cannot read the note's component = %+v, %v", got, err)
	}

	got := f.gw.DecideApprovals(f.ctx, f.actor, storage.ApprovalApprove, []string{note, proposal}, inbox(allRelScopes()))
	if got[0].Err != nil || got[0].Kind != "fake_note" || got[1].Err != nil || got[1].Done.Relationship == nil {
		t.Fatalf("approve both = %+v, %+v", got[0], got[1])
	}
	if n := f.count(t, `select count(*) from fake_note where state = 'approved'`); n != 1 {
		t.Errorf("%d notes approved, want 1", n)
	}
	if n := f.count(t, `select count(*) from connection_relationship where upstream_instance = 'ge1'`); n != 1 {
		t.Errorf("the first kind made %d connections, want 1", n)
	}
}
