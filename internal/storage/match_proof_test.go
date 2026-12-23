package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What counts as proof when a match links a record (#3889, ADR-3889.2): only
// what the thing's own outpost read from it, or read from a service through a
// link that is trusted. A value somebody typed or pushed is no more than what
// that person could do by hand.

// tooLong is a value too long to compare, so the match reads it as none.
var tooLong = strings.Repeat("x", 300)

// typedMatches is the ids of the records that wait as a typed match.
func (r *matchRig) typedMatches() []string {
	r.t.Helper()
	var out []string
	for _, a := range r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalTypedMatch}, allApprovalScopes()) {
		out = append(out, a.Subject.Name)
	}
	return out
}

func (r *matchRig) wantWaits(when string, want ...string) {
	r.t.Helper()
	if got := r.typedMatches(); strings.Join(got, " ") != strings.Join(want, " ") {
		r.t.Errorf("%s: %v wait in Approvals, want %v", when, got, want)
	}
}

func (r *matchRig) wantTrusted(when, service, value string, want bool) {
	r.t.Helper()
	if got := r.trusted(service, value); got != want {
		r.t.Errorf("%s: the link of %s is trusted %v, want %v", when, value, got, want)
	}
}

// Whoever may push for a component can send any value as its reading, so a
// pushed value is not the component's word. The outpost's own reading is, even
// one that says what it said before, and it takes the place of a pushed value.
func TestAPushedValueIsNoProofForAMatch(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")

	r.pushed("codec-1", "serial-number", "SN1", time.Now())
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("pushed", "cloud", "d1", "")
	r.wantFound("pushed", "cloud", "d1", storage.MatchTyped, 1)
	r.wantWaits("pushed", "d1")

	// The outpost reads the same value from the codec: it links on its own.
	r.says("codec-1", "serial-number", "SN1")
	r.match()
	r.wantLink("read by the outpost", "cloud", "d1", "codec-1 by match")
	r.wantTrusted("read by the outpost", "cloud", "d1", true)
	r.wantWaits("read by the outpost")

	// A push of what the codec says already takes nothing away.
	r.pushed("codec-1", "serial-number", "SN1", time.Now())
	r.match()
	r.wantTrusted("the same value pushed", "cloud", "d1", true)

	// A push of another device's serial number, dated a year ahead so no later
	// reading looks newer, links nothing. The next reading, though it says
	// what the last one did, puts the codec's own value back.
	r.says("codec-2", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "d9", "serial-number=SN9")
	r.match()
	r.pushed("codec-2", "serial-number", "SN9", time.Now().AddDate(1, 0, 0))
	r.match()
	r.wantLink("another device's serial number pushed", "cloud", "d9", "")
	r.wantTrusted("the codec's own value pushed away", "cloud", "d2", false)
	r.says("codec-2", "serial-number", "SN2")
	r.match()
	r.wantFound("read again", "cloud", "d9", storage.MatchNone, 0)
	r.wantLink("read again", "cloud", "d2", "codec-2 by match")
	r.wantTrusted("read again", "cloud", "d2", true)
}

// A link stands as it would if the match made it now. When the value the codec
// reported goes and only a typed one is left, whose typist could not make the
// link by hand, the link ends and the record waits in Approvals. One a typist
// who may link by hand holds up stays, and so does one made before typists
// were kept, which is not trusted and never becomes so on that value.
func TestATrustedMatchLinkEndsWhenOnlyAnUnentitledTypedValueIsLeft(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for i, c := range []string{"codec-1", "codec-2", "codec-3"} {
		n := string(rune('1' + i))
		r.at(c, "", "")
		r.says(c, "serial-number", "SN"+n)
		r.hears("cloud", "ucc-device-id", "d"+n, "serial-number=SN"+n)
	}
	r.match()
	for _, d := range []string{"d1", "d2", "d3"} {
		r.wantTrusted("reported", "cloud", d, true)
	}
	// d3's link was made before typists were kept.
	_, err := r.conn.Exec(r.ctx, `update manages_match m set trusted = false from manages_relationship x where x.id = m.relationship_id and x.value = 'd3'`)
	r.must(err)

	r.typedBy(r.person("editor-1", r.on("operator", "codec-1")), "codec-1", "serial-number", "SN1")
	r.typedBy(r.person("both", r.on("operator", "codec-2"), r.on("operator", "cloud")), "codec-2", "serial-number", "SN2")
	r.typedBy(r.person("editor-3", r.on("operator", "codec-3")), "codec-3", "serial-number", "SN3")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.says(c, "serial-number", tooLong)
	}
	r.match()

	r.wantLink("left on an editor's typed value", "cloud", "d1", "")
	r.wantFound("left on an editor's typed value", "cloud", "d1", storage.MatchTyped, 1)
	r.wantWaits("left on an editor's typed value", "d1")
	if n := r.count(`select count(*) from match_ended`); n != 0 {
		t.Errorf("the match remembers %d links as ended by a person, want none", n)
	}
	r.wantLink("left on the value of someone who may link", "cloud", "d2", "codec-2 by match")
	r.wantTrusted("left on the value of someone who may link", "cloud", "d2", true)
	r.wantLink("made before typists were kept", "cloud", "d3", "codec-3 by match")
	r.wantTrusted("made before typists were kept", "cloud", "d3", false)

	// Each codec says its value again: every link stands on it.
	for i, c := range []string{"codec-1", "codec-3"} {
		n := string(rune('1' + 2*i))
		r.says(c, "serial-number", "SN"+n)
		r.match()
		r.wantLink("reported again", "cloud", "d"+n, c+" by match")
		r.wantTrusted("reported again", "cloud", "d"+n, true)
	}
	r.wantWaits("reported again")
}

// A link the match no longer finds stays, as it always has, but nothing holds
// it up, so it is not trusted. A value typed on some other codec does not take
// its trust away: nobody takes by typing what they could not take by hand.
func TestAMatchLinkNothingHoldsUpIsNotTrusted(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "mac-address", "M1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "mac-address=M1")
	r.match()
	r.wantLink("reported", "cloud", "d1", "codec-1 by match")

	// The driver's first line now finds codec-2, on its editor's word alone.
	r.typedBy(r.person("editor-2", r.on("operator", "codec-2")), "codec-2", "serial-number", "SN1")
	r.match()
	r.wantLink("typed on another codec", "cloud", "d1", "codec-1 by match")
	r.wantTrusted("typed on another codec", "cloud", "d1", true)

	// codec-2 reports it: the record is codec-2's now, and the link waits to
	// be moved.
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.wantLink("reported by another codec", "cloud", "d1", "codec-1 by match")
	r.wantTrusted("reported by another codec", "cloud", "d1", false)

	// Neither says anything of it.
	r.says("codec-2", "serial-number", tooLong)
	r.typedBy(r.person("admin", storage.GrantSpec{Role: "operator", ScopeKind: "all"}), "codec-2", "serial-number", "SN-other")
	r.match()
	r.wantTrusted("reported by codec-1 alone again", "cloud", "d1", true)
	r.says("codec-1", "mac-address", tooLong)
	r.match()
	r.wantFound("said by nobody", "cloud", "d1", storage.MatchNone, 0)
	r.wantTrusted("said by nobody", "cloud", "d1", false)
}

// Every field a line compares is held to the same rule, not only the one it
// looks the thing up by: a codec that reports its maker, with another device's
// serial number typed on it, has not said it is that device.
func TestAMatchLineTakesEveryFieldsProof(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.product("two-fields", strings.Replace(matchingSpec, `"record[\"serial-number\"] == component[\"serial-number\"]",`,
		`"record[\"manufacturer\"] == component[\"manufacturer\"] && record[\"serial-number\"] == component[\"serial-number\"]",`, 1))
	r.at("cloud", "two-fields", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
	}
	r.says("codec-1", "manufacturer", "Acme")
	r.typedBy(r.person("editor-1", r.on("operator", "codec-1")), "codec-1", "serial-number", "SN1")
	r.says("codec-2", "manufacturer", "Bolt")
	r.typedBy(r.person("both", r.on("operator", "codec-2"), r.on("operator", "cloud")), "codec-2", "serial-number", "SN2")
	r.says("codec-3", "manufacturer", "Core")
	r.says("codec-3", "serial-number", "SN3")
	r.hears("cloud", "ucc-device-id", "d1", "manufacturer=Acme", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "manufacturer=Bolt", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "d3", "manufacturer=Core", "serial-number=SN3")
	r.match()
	r.wantLink("one field typed by its editor", "cloud", "d1", "")
	r.wantWaits("one field typed by its editor", "d1")
	r.wantLink("one field typed by someone who may link", "cloud", "d2", "codec-2 by match")
	r.wantLink("both reported", "cloud", "d3", "codec-3 by match")
}

// What one service says of a codec can prove it to another service, but only
// when an outpost read it from the first one, over a link that is trusted.
// Whoever may push for the first service could send any serial number.
func TestAPushedRecordIsNoProofForAnotherService(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("edge", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "mac-address", "M1")
	r.hearsFrom(storage.PushWriter(), "cloud", "ucc-device-id", "d1", "mac-address=M1", "serial-number=SN9")
	r.hears("edge", "ucc-device-id", "e9", "serial-number=SN9")
	r.match()
	r.wantLink("the codec's own address", "cloud", "d1", "codec-1 by match")
	r.wantLink("a serial number pushed for the first service", "edge", "e9", "")
	r.wantWaits("a serial number pushed for the first service", "e9")

	// The outpost reads the same record from the first service.
	r.hears("cloud", "ucc-device-id", "d1", "mac-address=M1", "serial-number=SN9")
	r.match()
	r.wantLink("read from the first service", "edge", "e9", "codec-1 by match")
	r.wantTrusted("read from the first service", "edge", "e9", true)

	// Nothing holds the first link up any more, so it proves nothing, and the
	// link that stood on it ends.
	r.says("codec-1", "mac-address", tooLong)
	r.match()
	r.wantTrusted("the first link stands on nothing", "cloud", "d1", false)
	r.wantLink("proved by a link that is not trusted", "edge", "e9", "")
	r.wantWaits("proved by a link that is not trusted", "e9")
}

// A link a person made by hand is their word, not proof: they could make it to
// a display they may edit from a record that says another device's serial
// number. Nothing keeps who made it, so a value an outpost read from the
// service over it vouches for nobody, and a record another service matches by
// it waits in Approvals.
func TestAValueThroughAHandMadeLinkIsNoProofForAnotherService(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("edge", "platform", "")
	r.at("codec-1", "", "")
	r.hears("edge", "ucc-device-id", "e1", "serial-number=SN9")
	r.match()
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "edge", DownstreamKind: "component",
		Downstream: "codec-1", Key: "ucc-device-id", Value: "e1"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d9", "serial-number=SN9")
	r.match()
	r.wantLink("the hand-made link", "edge", "e1", "codec-1 by hand")
	r.wantLink("found over a hand-made link", "cloud", "d9", "")
	r.wantFound("found over a hand-made link", "cloud", "d9", storage.MatchTyped, 1)
	r.wantWaits("found over a hand-made link", "d9")
}

// A reading the outpost took before a push, landing after it, is not what the
// codec says now: it does not take the pushed value's place, whether it says
// what the outpost's last reading did or something else. The next reading does.
func TestALateReadingDoesNotReplaceANewerPush(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	want := func(when, value string, polled bool) {
		t.Helper()
		var v string
		var ok bool
		r.must(r.conn.QueryRow(r.ctx, `select value, polled from match_value where owner_id = $1 and not declared`, r.ids["codec-1"]).Scan(&v, &ok))
		if v != value || ok != polled {
			t.Errorf("%s: the value is %s, polled %v, want %s, %v", when, v, ok, value, polled)
		}
	}
	r.pushed("codec-1", "serial-number", "SN9", time.Now())
	want("pushed", "SN9", false)
	for _, late := range []string{"SN1", "SN5"} {
		r.landValue(storage.OutpostWriter(r.ids["codec-1"], "own"), "codec-1", "serial-number", late, "own", time.Now().Add(-time.Hour))
		want("a late reading of "+late, "SN9", false)
	}
	r.says("codec-1", "serial-number", "SN1")
	want("read again", "SN1", true)
}

// The second read of a newly compared field may put a pushed value where the
// outpost's was. It is a pushed value then, not the outpost's.
func TestARefillKeepsNoProofForAnotherValue(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	polled := func() (v string, ok bool) {
		r.must(r.conn.QueryRow(r.ctx, `select value, polled from match_value where owner_id = $1 and not declared`, r.ids["codec-1"]).Scan(&v, &ok))
		return
	}
	if v, ok := polled(); v != "SN1" || !ok {
		t.Fatalf("the reading is kept as %s, polled %v", v, ok)
	}
	// A push landed unseen while the field's driver was being saved.
	_, err := r.conn.Exec(r.ctx, `alter table property disable trigger match_value_keep`)
	r.must(err)
	r.pushed("codec-1", "serial-number", "SN9", time.Now().Add(time.Second))
	_, err = r.conn.Exec(r.ctx, `alter table property enable trigger match_value_keep`)
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `update match_key set refilled = false, added_at = now() - interval '1 minute'`)
	r.must(err)
	r.match()
	if v, ok := polled(); v != "SN9" || ok {
		t.Errorf("after the second read the value is %s, polled %v, want the pushed SN9, not polled", v, ok)
	}
}

// A component and a service that say what they said before cost the match
// nothing: no row is written and no mark is left for the pass.
func TestASteadyReadingWritesNothingForTheMatch(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	land := func() {
		r.says("codec-1", "serial-number", "SN1")
		r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	}
	land()
	r.match()
	rows := func() (out string) {
		r.must(r.conn.QueryRow(r.ctx, `select (select string_agg(xmin::text || ctid::text, ' ') from match_value) || '/' ||
			(select string_agg(xmin::text || ctid::text, ' ') from service_record_field) || '/' || (select count(*) from match_due)`).Scan(&out))
		return
	}
	before := rows()
	land()
	if after := rows(); after != before {
		t.Errorf("the match's rows went from %s to %s on a reading that said the same", before, after)
	}
}

// A typist's word counts only while they could still make the link by hand.
// When they lose the grant, are turned off, or their role loses what it
// allowed, the links that stand on their word are looked at again with
// nothing else written: each ends, and its record waits in Approvals. A grant
// they gain does the same the other way.
func TestATypistsGrantChangeLooksAtTheirLinksAgain(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for i, c := range []string{"codec-1", "codec-2", "codec-3", "codec-4"} {
		n := string(rune('1' + i))
		r.at(c, "", "")
		r.hears("cloud", "ucc-device-id", "d"+n, "serial-number=SN"+n)
	}
	r.match()
	grantOn := func(who, role, component string) string {
		t.Helper()
		g, err := r.gw.CreateGrant(r.ctx, "", who, r.on(role, component), all)
		r.must(err)
		return g.ID
	}
	revoked := r.person("revoked", r.on("operator", "codec-1"))
	platform := grantOn(revoked, "operator", "cloud")
	r.typedBy(revoked, "codec-1", "serial-number", "SN1")
	turnedOff := r.person("turned-off", r.on("operator", "codec-2"), r.on("operator", "cloud"))
	r.typedBy(turnedOff, "codec-2", "serial-number", "SN2")
	member := r.person("member", r.on("operator", "codec-3"))
	g, err := r.gw.CreateGroup(r.ctx, "", storage.GroupSpec{Name: "platform-team"}, all)
	r.must(err)
	_, err = r.gw.CreateGroupGrant(r.ctx, "", g.Name, r.on("operator", "cloud"), all)
	r.must(err)
	r.must(r.gw.AddGroupMember(r.ctx, "", g.Name, member, all))
	r.typedBy(member, "codec-3", "serial-number", "SN3")
	later := r.person("later", r.on("operator", "codec-4"))
	r.typedBy(later, "codec-4", "serial-number", "SN4")
	r.match()
	for _, d := range []string{"d1", "d2", "d3"} {
		r.wantTrusted("typed by someone who may link", "cloud", d, true)
	}
	r.wantWaits("typed by someone who may link", "d4")

	// Someone stays to own the install once one typist is turned off.
	r.person("owner", storage.GrantSpec{Role: "owner", ScopeKind: "all"})
	r.must(r.gw.RevokeGrant(r.ctx, "", revoked, platform, all))
	r.must(r.gw.SetUserActive(r.ctx, "", turnedOff, false, all))
	r.must(r.gw.RemoveGroupMember(r.ctx, "", g.Name, member, all))
	grantOn(later, "operator", "cloud")
	r.match()
	for _, d := range []string{"d1", "d2", "d3"} {
		r.wantLink("its typist may no longer link", "cloud", d, "")
	}
	r.wantLink("its typist may link now", "cloud", "d4", "codec-4 by match")
	r.wantTrusted("its typist may link now", "cloud", "d4", true)
	r.wantWaits("its typists' grants changed", "d1", "d2", "d3")
}

// Whoever may edit a component's endpoint can aim it at a host that answers
// with another device's serial number, and its outpost would then read that
// value from "the component". So a reading is proof only while every endpoint
// of the component, when it was read and now, was last set up by nobody known
// (the lab seed, config) or by someone who could make the link by hand; any
// other reading is that person's word, and the record waits in Approvals. Only
// an edit that changes what the endpoint reads from, or where it is collected,
// sets it up again.
func TestAReadingThroughAnEndpointItsEditorSteeredIsTheirWord(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("panel-1", "", "")
	r.at("panel-2", "", "")
	editor := r.person("panel-editor", r.on("operator", "panel-1"), r.on("operator", "panel-2"))
	admin := r.person("admin", storage.GrantSpec{Role: "operator", ScopeKind: "all"})
	endpoint := func(who, component, target string) string {
		t.Helper()
		ep, err := r.gw.CreateEndpoint(r.ctx, who, storage.EndpointSpec{Transport: "icmp", Component: &component,
			Params: []byte(`{"target":"` + target + `"}`)}, all)
		r.must(err)
		return ep.ID
	}
	r.hears("cloud", "ucc-device-id", "d9", "serial-number=SN9")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")

	// The panel's editor aims panel-1 at a host that says it is SN9.
	steered := endpoint(editor, "panel-1", "10.0.0.66")
	r.says("panel-1", "serial-number", "SN9")
	r.match()
	r.wantLink("read through an endpoint its editor set up", "cloud", "d9", "")
	r.wantFound("read through an endpoint its editor set up", "cloud", "d9", storage.MatchTyped, 1)
	r.wantWaits("read through an endpoint its editor set up", "d9")

	// Someone who may link it edits only the endpoint's label: that vouches
	// for no host, so the endpoint is still the editor's, and so is the next
	// reading through it.
	label := "front panel"
	_, err := r.gw.UpdateEndpoint(r.ctx, admin, steered, storage.EndpointPatch{Label: &label}, all, all)
	r.must(err)
	r.says("panel-1", "serial-number", "SN9")
	r.match()
	r.wantLink("only the label edited by someone who may link", "cloud", "d9", "")
	r.wantWaits("only the label edited by someone who may link", "d9")

	// They set the endpoint up again: the reading taken before is still the
	// editor's word, and the next one, through the endpoint they set up, is
	// proof.
	_, err = r.gw.UpdateEndpoint(r.ctx, admin, steered, storage.EndpointPatch{Params: []byte(`{"target":"10.0.0.1"}`)}, all, all)
	r.must(err)
	r.match()
	r.wantLink("a reading from before the endpoint was set up again", "cloud", "d9", "")
	r.wantWaits("a reading from before the endpoint was set up again", "d9")
	r.says("panel-1", "serial-number", "SN9")
	r.match()
	r.wantLink("the endpoint set up by someone who may link", "cloud", "d9", "panel-1 by match")
	r.wantTrusted("the endpoint set up by someone who may link", "cloud", "d9", true)

	// An admin's endpoint on panel-2 links it; once the editor repoints it,
	// the trusted link ends and waits.
	ep2 := endpoint(admin, "panel-2", "10.0.0.2")
	r.says("panel-2", "serial-number", "SN2")
	r.match()
	r.wantTrusted("an admin's endpoint", "cloud", "d2", true)
	_, err = r.gw.UpdateEndpoint(r.ctx, editor, ep2, storage.EndpointPatch{Params: []byte(`{"target":"10.0.0.66"}`)}, all, all)
	r.must(err)
	r.match()
	r.wantLink("the editor repointed the endpoint", "cloud", "d2", "")
	r.wantWaits("the editor repointed the endpoint", "d2")
	r.says("panel-2", "serial-number", "SN2")
	r.match()
	r.wantWaits("read through the endpoint the editor repointed", "d2")

	// The editor's endpoint goes: the reading taken through it is still their
	// word, and the next one is the component's own.
	r.must(r.gw.DeleteEndpoint(r.ctx, admin, ep2, all, all))
	r.match()
	r.wantLink("a reading from before the editor's endpoint was deleted", "cloud", "d2", "")
	r.wantWaits("a reading from before the editor's endpoint was deleted", "d2")
	r.says("panel-2", "serial-number", "SN2")
	r.match()
	r.wantLink("the editor's endpoint deleted", "cloud", "d2", "panel-2 by match")
	r.wantTrusted("the editor's endpoint deleted", "cloud", "d2", true)
}

// An outpost's batch takes the match values it reads in one sorted pass before
// it lands anything, the order a push takes them in, so the two never hold
// each other's rows. Here a push holds the first of a codec's two values, and
// the outpost's batch reads that one as before and the second as new: it waits
// for the first while holding nothing of the second.
func TestAnOutpostBatchTakesItsMatchValuesInOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-1", "mac-address", "M1")
	r.pushed("codec-1", "serial-number", "SN9", time.Now())
	r.pushed("codec-1", "mac-address", "M9", time.Now())
	type row struct{ key, name string }
	var rows []row
	q, err := r.conn.Query(r.ctx, `select v.key_id::text, t.name from match_value v join property_type t on t.id = v.key_id
		where v.owner_id = $1 and not v.declared order by v.owner_id, v.key_id`, r.ids["codec-1"])
	r.must(err)
	for q.Next() {
		var x row
		r.must(q.Scan(&x.key, &x.name))
		rows = append(rows, x)
	}
	r.must(q.Err())
	if len(rows) != 2 {
		t.Fatalf("the codec has %d match values, want two", len(rows))
	}
	first, second := rows[0], rows[1]
	says := map[string]string{"serial-number": "SN1", "mac-address": "M1"}

	push, err := r.conn.Begin(r.ctx)
	r.must(err)
	defer func() { _ = push.Rollback(r.ctx) }()
	_, err = push.Exec(r.ctx, `select 1 from match_value where owner_id = $1 and key_id = $2 and not declared for update`, r.ids["codec-1"], first.key)
	r.must(err)

	done := make(chan error, 1)
	go func() {
		_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.OutpostWriter(r.ids["codec-1"], "own"),
			Properties: []storage.PropertySampleWrite{
				{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: first.name, Value: says[first.name], Source: "own", TS: time.Now()},
				{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: second.name, Value: "new", Source: "own", TS: time.Now()}}})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !waitsOnTx(t, push) {
		if time.Now().After(deadline) {
			t.Fatal("the outpost's batch never waited on the value the push holds")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := push.Exec(r.ctx, `select 1 from match_value where owner_id = $1 and key_id = $2 and not declared for update nowait`, r.ids["codec-1"], second.key); err != nil {
		t.Errorf("the outpost's batch held the second value while it waited for the first, so a push taking both would deadlock with it: %v", err)
	}
	_ = push.Rollback(r.ctx)
	r.must(<-done)
}
