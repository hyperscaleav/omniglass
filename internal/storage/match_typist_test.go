package storage_test

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A match never does what you could not do by hand (#3889, ADR-3889.2). A value
// a component reports of itself links a record on its own. A value a person
// typed links it on its own only when that person may update both the service
// and the thing, as a link made by hand needs; otherwise the record waits in
// Approvals for someone who may.

// person makes a person holding each grant and returns their user id.
func (r *matchRig) person(name string, grants ...storage.GrantSpec) string {
	r.t.Helper()
	p, err := r.gw.CreatePerson(r.ctx, "", storage.PersonSpec{Username: name}, all)
	r.must(err)
	for _, g := range grants {
		_, err := r.gw.CreateGrant(r.ctx, "", p.ID, g, all)
		r.must(err)
	}
	return p.ID
}

// on is a grant of a role on one component.
func (r *matchRig) on(role, component string) storage.GrantSpec {
	return storage.GrantSpec{Role: role, ScopeKind: "component", ScopeID: r.ids[component]}
}

// typedBy sets a value as a person does: who types it, on what.
func (r *matchRig) typedBy(who, component, key, value string) {
	r.t.Helper()
	raw, _ := json.Marshal(value)
	_, err := r.gw.SetProperty(r.ctx, who, "component", r.ids[component], key, "", raw, all, all)
	r.must(err)
}

// trusted is whether the record's live link is one a command may go through
// on the grant of the component it leads to alone.
func (r *matchRig) trusted(service, value string) bool {
	r.t.Helper()
	var ok bool
	r.must(r.conn.QueryRow(r.ctx, `select coalesce((select m.trusted from manages_relationship x join manages_match m on m.relationship_id = x.id
		where x.upstream_component_id = $1 and x.value = $2 and x.ended_at is null), false)`, r.ids[service], value).Scan(&ok))
	return ok
}

func TestATypedValueLinksOnItsOwnOnlyWhenItsTypistCouldLinkByHand(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3", "codec-4"} {
		r.at(c, "", "")
	}

	// codec-1's editor may not update the platform: their typed value finds
	// the record, and it waits for someone who may.
	editor := r.person("codec-1-editor", r.on("operator", "codec-1"))
	r.typedBy(editor, "codec-1", "serial-number", "SN1")
	// Nobody is known to have typed codec-2's value.
	r.typedBy("", "codec-2", "serial-number", "SN2")
	// codec-3's typist may update both the platform and codec-3.
	both := r.person("codec-3-and-cloud", r.on("operator", "codec-3"), r.on("operator", "cloud"))
	r.typedBy(both, "codec-3", "serial-number", "SN3")
	// codec-4 reports its own.
	r.says("codec-4", "serial-number", "SN4")
	for i, sn := range []string{"SN1", "SN2", "SN3", "SN4"} {
		r.hears("cloud", "ucc-device-id", "d"+string(rune('1'+i)), "serial-number="+sn)
	}
	r.match()

	r.wantLink("typed by an editor of the codec alone", "cloud", "d1", "")
	r.wantFound("typed by an editor of the codec alone", "cloud", "d1", storage.MatchTyped, 1)
	r.wantLink("typed by nobody known", "cloud", "d2", "")
	r.wantFound("typed by nobody known", "cloud", "d2", storage.MatchTyped, 1)
	r.wantLink("typed by an editor of both", "cloud", "d3", "codec-3 by match")
	r.wantLink("reported by the codec", "cloud", "d4", "codec-4 by match")
	for _, d := range []string{"d3", "d4"} {
		if !r.trusted("cloud", d) {
			t.Errorf("the link of %s is not trusted", d)
		}
	}

	// The two that wait are Approvals items, each with its one codec, and only
	// for someone who may update the platform.
	items := r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalTypedMatch}, allApprovalScopes())
	if len(items) != 2 {
		t.Fatalf("%d typed matches wait, want two: %+v", len(items), items)
	}
	byRecord := map[string]storage.Approval{}
	for _, a := range items {
		byRecord[a.Subject.Name] = a
		if !a.CanApprove || len(a.Choices) != 1 || a.Permission != "component:update" || a.Reason == "" {
			t.Errorf("the item for %s = %+v", a.Subject.Name, a)
		}
	}
	if got := choiceNames(byRecord["d1"]); len(got) != 1 || got[0] != "codec-1" {
		t.Errorf("d1 would link to %v, want codec-1", got)
	}
	editorScopes := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: scope.Set{IDs: []string{r.ids["codec-1"]}}, SystemRead: all}, LocationRead: all}
	if mine := r.approvals(storage.ApprovalFilter{}, editorScopes); len(mine) != 0 {
		t.Errorf("the codec's editor sees %d items, want none: %+v", len(mine), mine)
	}

	// Someone who may update both approves d1, and it links as a person's.
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: byRecord["d1"].ID}}, allApprovalScopes())
	r.must(err)
	if len(res) != 1 || res[0].Err != nil || res[0].RelationshipID == "" {
		t.Fatalf("approving d1 = %+v", res)
	}
	r.wantLink("approved", "cloud", "d1", "codec-1 by proposal")
	r.match()
	r.wantLink("approved, then matched again", "cloud", "d1", "codec-1 by proposal")
	if got := r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalTypedMatch}, allApprovalScopes()); len(got) != 1 || got[0].Subject.Name != "d2" {
		t.Errorf("after the approval %+v wait, want d2 alone", got)
	}

	// Someone who may update both types d2's value again (another value
	// first, since typing the value it holds changes nothing): it links on its
	// own.
	admin := r.person("admin", storage.GrantSpec{Role: "operator", ScopeKind: "all"})
	r.typedBy(admin, "codec-2", "serial-number", "SN-other")
	r.typedBy(admin, "codec-2", "serial-number", "SN2")
	r.match()
	r.wantLink("retyped by an editor of both", "cloud", "d2", "codec-2 by match")
	if !r.trusted("cloud", "d2") {
		t.Error("the link d2 retyped by an editor of both is not trusted")
	}
	r.none("every record linked")
}
