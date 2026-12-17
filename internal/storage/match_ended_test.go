package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a person ended stays ended (#3760): the match never makes again a link
// a person ended, whoever made it, nor one whose ended row was purged, for
// observation and management both.

// A link a match made, ended and then purged, is not made again, and
// neither is the management relationship beside it.
func TestAPurgedMatchLinkIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	obs, mgmt := r.relationship("observation_relationship", "cloud", "d1"), r.relationship("management_relationship", "cloud", "d1")
	r.must(r.gw.EndRelationship(r.ctx, "", obs, allRelScopes()))
	r.must(r.gw.PurgeRelationship(r.ctx, "", obs, allRelScopes()))
	r.must(r.gw.PurgeRelationship(r.ctx, "", mgmt, allRelScopes()))
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("after a person purged it", "cloud", "d1", "")
	r.wantFound("after a person purged it", "cloud", "d1", storage.MatchUnlinked, 1)
	if n := r.count(`select count(*) from management_relationship`); n != 0 {
		t.Errorf("%d management relationships after a person purged it", n)
	}
}

// A person who ends a management relationship a match made keeps it ended,
// even while the observation beside it stays.
func TestAnEndedManagementIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	mgmt := r.relationship("management_relationship", "cloud", "d1")
	r.must(r.gw.EndRelationship(r.ctx, "", mgmt, allRelScopes()))
	r.must(r.gw.PurgeRelationship(r.ctx, "", mgmt, allRelScopes()))
	// Something that marks the record again: the codec says its value anew.
	r.says("codec", "serial-number", "SN1-new")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("the observation", "cloud", "d1", "codec by match")
	if n := r.count(`select count(*) from management_relationship`); n != 0 {
		t.Errorf("%d management relationships after a person ended it", n)
	}
}

// A link a person made by hand and then ended is not made again by the match.
func TestAnEndedHandLinkIsNotMadeAgainByTheMatch(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN9")
	made, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "observation", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec", Key: "ucc-device-id", Value: "d9"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d9", "serial-number=SN9")
	r.match()
	r.must(r.gw.EndRelationship(r.ctx, "", made.ID, allRelScopes()))
	r.hears("cloud", "ucc-device-id", "d9", "serial-number=SN9")
	r.match()
	r.wantLink("after a person ended a hand link", "cloud", "d9", "")
	r.wantFound("after a person ended a hand link", "cloud", "d9", storage.MatchUnlinked, 1)
}

// Two records of one service that match one component are several: neither
// links, and both wait in Unmatched saying why.
func TestTwoRecordsOnOneComponentNeitherLink(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.match()
	r.wantLink("the first", "cloud", "d1", "")
	r.wantLink("the second", "cloud", "d2", "")
	r.wantFound("the first", "cloud", "d1", storage.MatchShared, 1)
	r.wantReason("two records on one component", "cloud", "d2", "Something else this service reports has serial number SN1 too, so neither links by itself")
	if n := r.count(`select count(*) from management_relationship`); n != 0 {
		t.Errorf("%d management relationships", n)
	}
	// A third that comes after one is linked by hand does not link either.
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "observation", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN1")
	r.match()
	r.wantLink("one more", "cloud", "d3", "")
	r.wantFound("one more", "cloud", "d3", storage.MatchShared, 1)
}

// A sample that arrives late never replaces a newer value the component
// reported.
func TestALateSampleNeverReplacesANewerValue(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("codec", "", "")
	reported := func(v string, ago time.Duration) {
		_, err := r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
			values (now() - $3::interval, 'component', $1, (select id from property_type where name = 'serial-number'), to_jsonb($2::text), 'observed', 'snmp')`,
			r.ids["codec"], v, fmt.Sprintf("%d seconds", int(ago.Seconds())))
		r.must(err)
	}
	reported("A", 100*time.Second)
	reported("A", 10*time.Second)
	reported("B", 50*time.Second)
	var v string
	r.must(r.conn.QueryRow(r.ctx, `select value from match_value where component_id = $1`, r.ids["codec"]).Scan(&v))
	if v != "A" {
		t.Errorf("the newest reading is A, the match reads %q", v)
	}
}

// A second record that comes to match a component a first one is already
// linked to does not link, and the first keeps its link: a match never ends
// one. The first is looked at again, so its link says the match now differs.
func TestASecondRecordOnALinkedComponentDoesNotLink(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("the first", "cloud", "d1", "codec by match")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.match()
	r.wantLink("the second", "cloud", "d2", "")
	r.wantFound("the second", "cloud", "d2", storage.MatchShared, 1)
	r.wantLink("the first, after", "cloud", "d1", "codec by match")
	r.wantFound("the first, after", "cloud", "d1", storage.MatchShared, 1)
}
