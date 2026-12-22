package storage_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service's records link to components and systems by its driver's match
// lines (#3760). Each test lands records as a batch does, then runs the pass
// the clock runs.

// matchingSpec is a platform that lists devices, each with its serial number
// and the room it is in, and rooms; it matches a device by serial number,
// then by MAC address, and a room through the devices in it.
const matchingSpec = `{"version": 1, "transport": "https",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "443"}],
	"polls": [
		{"name": "devices", "schedule": {"every": "30s"}, "records": "devices", "request": {"path": "/devices"},
			"record_key": {"key": "ucc-device-id", "extract": {"jsonpath": "id"}},
			"emits": [{"name": "serial-number", "extract": {"jsonpath": "sn"}}, {"name": "mac-address", "extract": {"jsonpath": "mac"}},
				{"name": "ucc-room-id", "extract": {"jsonpath": "room"}}, {"name": "manufacturer", "extract": {"jsonpath": "make"}}]},
		{"name": "rooms", "schedule": {"every": "30s"}, "records": "rooms", "request": {"path": "/rooms"},
			"record_key": {"key": "ucc-room-id", "extract": {"jsonpath": "id"}},
			"emits": [{"name": "room-status", "extract": {"jsonpath": "status"}}]}],
	"provides": [
		{"type": "manages", "instances": "records", "for": "component", "record_key": {"key": "ucc-device-id"}, "match": [
			"record[\"serial-number\"] == component[\"serial-number\"]",
			"record[\"mac-address\"] == component[\"mac-address\"]"]},
		{"type": "manages", "instances": "records", "for": "system", "record_key": {"key": "ucc-room-id"}, "match": [
			"any(members, #[\"ucc-room-id\"] == record[\"ucc-room-id\"])"]}]}`

// anyMatch is a caller who may update the whole fleet.
var anyMatch = storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}

type matchRig struct {
	*heardRig
	batch int
	// typist is a person who may update the whole fleet, who types values
	// the match may link by on their own (#3889).
	typist string
}

func newMatchRig(t *testing.T) *matchRig {
	t.Helper()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", matchingSpec)
	return r
}

func (r *matchRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// location makes a location, inside parent when it is named.
func (r *matchRig) location(name, parent string) {
	r.t.Helper()
	spec := storage.LocationSpec{Name: name, LocationType: "campus"}
	if parent != "" {
		spec.LocationType, spec.ParentName = "building", &parent
	}
	l, err := r.gw.CreateLocation(r.ctx, "", spec, all, all)
	r.must(err)
	r.ids[name] = l.ID
}

func ptrOr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// at makes a component of a product at a location, either of which may be
// empty.
func (r *matchRig) at(name, product, location string) {
	r.t.Helper()
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: ptrOr(product), LocationName: ptrOr(location), Match: anyMatch}, all, all, all, all, all)
	if err != nil {
		r.t.Fatalf("component %s: %v", name, err)
	}
	r.ids[name] = c.ID
}

// system makes a system at a location with its members.
func (r *matchRig) system(name, location string, members ...string) {
	r.t.Helper()
	s, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: name, LocationName: ptrOr(location)}, all, all, all)
	r.must(err)
	r.ids[name] = s.ID
	for _, m := range members {
		r.must(r.gw.AddMember(r.ctx, "", name, m, all, all, all, all))
	}
}

func (r *matchRig) next() string {
	r.batch++
	return fmt.Sprintf("batch-%d", r.batch)
}

// says lands a value the component reported of itself: its outpost read it
// from the component's own endpoint, the one proof a match takes (#3889).
func (r *matchRig) says(component, key, value string) {
	r.t.Helper()
	r.landValue(storage.OutpostWriter(r.ids[component], "own"), component, key, value, "own", time.Now())
}

// pushed lands a value somebody pushed for the component.
func (r *matchRig) pushed(component, key, value string, at time.Time) {
	r.t.Helper()
	r.landValue(storage.PushWriter(), component, key, value, "script", at)
}

func (r *matchRig) landValue(w storage.KeyWriter, component, key, value, source string, at time.Time) {
	r.t.Helper()
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: w, Properties: []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: r.ids[component], Key: key, Value: value, Source: source, TS: at}}})
	r.must(err)
}

// typed sets a value as a person who may update the whole fleet does, so a
// match on it links on its own (#3889).
func (r *matchRig) typed(component, key, value string) {
	r.t.Helper()
	if r.typist == "" {
		r.typist = r.person("typist", storage.GrantSpec{Role: "operator", ScopeKind: "all"})
	}
	r.typedBy(r.typist, component, key, value)
}

// hears lands one record of a service with its fields ("serial-number=A1"),
// as the batch lane does: one with no live relationship is an unmatched
// record too. An outpost read them from the service.
func (r *matchRig) hears(service, key, value string, fields ...string) {
	r.t.Helper()
	r.hearsFrom(storage.OutpostWriter(r.ids[service], "own"), service, key, value, fields...)
}

// hearsFrom is hears, by the writer named.
func (r *matchRig) hearsFrom(w storage.KeyWriter, service, key, value string, fields ...string) {
	r.t.Helper()
	f := map[string]string{}
	for _, s := range fields {
		k, v, _ := strings.Cut(s, "=")
		f[k] = v
	}
	if key == "ucc-room-id" {
		f[key] = value
	}
	b := storage.IngestBatch{BatchID: r.next(), Writer: w,
		Records: []storage.ServiceRecordWrite{{ServiceID: r.ids[service], Key: key, Value: value, Fields: f}}}
	if r.link(service, value) == "" {
		now := time.Now()
		b.Unmatched = []storage.UnmatchedRecordWrite{{ManagedByID: r.ids[service], Key: key, Value: value, Count: 1, FirstAt: now, LastAt: now, Keys: []string{"manufacturer"}}}
	}
	_, err := r.gw.LandBatch(r.ctx, b)
	r.must(err)
}

func (r *matchRig) match() storage.MatchResult {
	r.t.Helper()
	res, err := r.gw.MatchRecords(r.ctx)
	r.must(err)
	return res
}

// link is what a service's record is linked to, as "name by how", or empty.
func (r *matchRig) link(service, value string) string {
	r.t.Helper()
	var out string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce((select coalesce(c.name, s.name) || ' by ' || r.by from manages_relationship r
		left join component c on c.id = r.downstream_component_id left join system s on s.id = r.downstream_system_id
		where r.upstream_component_id = $1 and r.value = $2 and r.ended_at is null), '')`, r.ids[service], value).Scan(&out))
	return out
}

func (r *matchRig) wantLink(when, service, value, want string) {
	r.t.Helper()
	if got := r.link(service, value); got != want {
		r.t.Errorf("%s: %s of %s is linked to %q, want %q", when, value, service, got, want)
	}
}

// wantFound checks what the pass kept for a record: the outcome and how many
// it found.
func (r *matchRig) wantFound(when, service, value, outcome string, found int) {
	r.t.Helper()
	var got string
	var n int
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(outcome, ''), found from service_record where service_id = $1 and value = $2`, r.ids[service], value).Scan(&got, &n))
	if got != outcome || n != found {
		r.t.Errorf("%s: %s found %s (%d), want %s (%d)", when, value, got, n, outcome, found)
	}
}

func (r *matchRig) count(sql string, args ...any) int {
	r.t.Helper()
	var n int
	r.must(r.conn.QueryRow(r.ctx, sql, args...).Scan(&n))
	return n
}

// relationship is the id of a record's live or last relationship of a type.
func (r *matchRig) relationship(table, service, value string) string {
	r.t.Helper()
	var id string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from `+table+` where upstream_component_id = $1 and value = $2 order by created_at desc limit 1`, r.ids[service], value).Scan(&id))
	return id
}

// One component in scope with the record's serial number links on its own,
// leaves the unmatched list, says which line did it, and writes no audit row.
func TestARecordLinksToTheOneComponentItsDriverMatches(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "north")
	r.at("codec-1", "", "north")
	r.at("codec-2", "", "north")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN2")
	audits := r.count(`select count(*) from audit_log`)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	if res := r.match(); res.Linked != 1 {
		t.Fatalf("linked %d records, want one", res.Linked)
	}
	r.wantLink("one match", "cloud", "d1", "codec-1 by match")
	if n := r.count(`select count(*) from unmatched_record`); n != 0 {
		t.Errorf("%d records still unmatched", n)
	}
	if n := r.count(`select count(*) from manages_match where line like 'record["serial-number"]%' and proof_relationship_id is null`); n != 1 {
		t.Errorf("%d links name the serial number line, want one", n)
	}
	if n := r.count(`select count(*) from audit_log`); n != audits {
		t.Errorf("a match wrote %d audit rows", n-audits)
	}
	if res := r.match(); res.Looked != 0 {
		t.Errorf("a pass with nothing changed looked at %d records", res.Looked)
	}
}

// A value typed by a person matches as a reported one does, and a name never
// does: a component named as the service names the record stays apart.
func TestATypedValueMatchesAndANameNeverDoes(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.hears("cloud", "ucc-device-id", "codec", "serial-number=SN1")
	r.match()
	r.wantLink("the same name", "cloud", "codec", "")
	r.wantFound("the same name", "cloud", "codec", storage.MatchNone, 0)
	r.typed("codec", "serial-number", "SN1")
	r.match()
	r.wantLink("once typed", "cloud", "codec", "codec by match")
}

// A line whose field the record does not say is skipped and the next one is
// tried; a record that says none of them says so.
func TestAnEmptyFieldSkipsItsLine(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.at("codec-2", "", "")
	r.at("blank", "", "")
	r.says("codec", "mac-address", "02:00:00:00:00:01")
	r.says("codec-2", "mac-address", "02:00:00:00:00:02")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=", "mac-address=02:00:00:00:00:01")
	r.hears("cloud", "ucc-device-id", "d2", "manufacturer=Acme")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN9", "mac-address=02:00:00:00:00:02")
	r.match()
	r.wantLink("no serial number", "cloud", "d1", "codec by match")
	r.wantLink("nothing to compare", "cloud", "d2", "")
	r.wantFound("nothing to compare", "cloud", "d2", storage.MatchNoField, 0)
	r.wantLink("a serial number nothing has", "cloud", "d3", "codec-2 by match")
}

// Two components with the value are never guessed between. The record stays
// unmatched, with the count, and links once one of them says something else.
func TestTwoCandidatesNeverLink(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	// The next line would find one: two on an earlier line still settle it.
	r.says("codec-2", "mac-address", "02:00:00:00:00:02")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "mac-address=02:00:00:00:00:02")
	r.match()
	r.wantLink("two have it", "cloud", "d1", "")
	r.wantFound("two have it", "cloud", "d1", storage.MatchSeveral, 2)
	if n := r.count(`select count(*) from unmatched_record where value = 'd1'`); n != 1 {
		t.Errorf("the record is unmatched on %d rows, want one", n)
	}
	r.says("codec-2", "serial-number", "SN2")
	r.match()
	r.wantLink("once one changed", "cloud", "d1", "codec-1 by match")
}

// The match scope: what is at the service's location or below it, and
// nothing a record says moves it. It follows the service and the component.
func TestARecordNeverLandsOutsideItsServicesLocation(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.location("north-b1", "north")
	r.location("south", "")
	r.at("north-cloud", "platform", "north")
	r.at("b1-cloud", "platform", "north-b1")
	r.at("fleet-cloud", "platform", "")
	r.at("below", "", "north-b1")
	r.at("outside", "", "south")
	r.at("nowhere", "", "")
	for c, sn := range map[string]string{"below": "SN-below", "outside": "SN-outside", "nowhere": "SN-nowhere"} {
		r.says(c, "serial-number", sn)
	}
	all3 := func(svc string) {
		for _, c := range []string{"below", "outside", "nowhere"} {
			r.hears(svc, "ucc-device-id", c, "serial-number=SN-"+c)
		}
	}
	all3("north-cloud")
	all3("b1-cloud")
	all3("fleet-cloud")
	r.match()
	want := func(when, svc string, links ...string) {
		t.Helper()
		for i, c := range []string{"below", "outside", "nowhere"} {
			r.wantLink(when, svc, c, links[i])
		}
	}
	want("at north", "north-cloud", "below by match", "", "")
	want("at a building", "b1-cloud", "below by match", "", "")
	want("with no location", "fleet-cloud", "below by match", "outside by match", "nowhere by match")
	r.wantFound("outside the scope", "north-cloud", "outside", storage.MatchNone, 0)

	// The component moves in, and the record links.
	north := "north"
	_, err := r.gw.MoveComponent(r.ctx, "", "outside", storage.ComponentMove{LocationName: &north, Match: anyMatch}, all, all, all)
	r.must(err)
	r.match()
	want("after it moved in", "north-cloud", "below by match", "outside by match", "")
	want("a building does not reach its campus", "b1-cloud", "below by match", "", "")
}

// Whatever a record says, its service's scope holds: fields that name the
// service's location, another component's ID or the component itself, and
// one record sent under many IDs.
func TestNoFieldARecordClaimsWidensTheScope(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.location("south", "")
	r.at("cloud", "platform", "north")
	r.at("target", "", "south")
	r.system("target-room", "south", "target")
	r.says("target", "serial-number", "SN1")
	r.says("target", "mac-address", "02:00:00:00:00:01")
	r.says("target", "ucc-room-id", "r1")
	for i, f := range [][]string{
		{"serial-number=SN1"}, {"mac-address=02:00:00:00:00:01"}, {"serial-number=SN1", "ucc-room-id=r1"},
		{"serial-number=SN1", "location=" + r.ids["south"], "component=" + r.ids["target"]},
	} {
		r.hears("cloud", "ucc-device-id", fmt.Sprintf("d%d", i), f...)
	}
	r.hears("cloud", "ucc-device-id", r.ids["target"], "serial-number=SN1")
	r.hears("cloud", "ucc-room-id", "r1")
	r.match()
	if n := r.count(`select count(*) from manages_relationship`); n != 0 {
		t.Fatalf("%d records landed outside the service's location", n)
	}
	// A member inside the scope does not bring in its system outside it.
	r.at("inside", "", "north")
	r.must(r.gw.AddMember(r.ctx, "", "target-room", "inside", all, all, all, all))
	r.says("inside", "ucc-room-id", "r1")
	r.match()
	r.wantLink("a system outside", "cloud", "r1", "")
}

// A service inside another component takes the nearest location above it. One
// whose chain has none matches nothing: only a service at the top of the
// fleet with no location matches everywhere.
func TestAServiceInsideAnotherNeverReachesTheWholeFleetByAccident(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("rack", "", "north")
	r.at("adrift", "", "")
	r.at("in-north", "", "north")
	r.at("elsewhere", "", "")
	r.says("in-north", "serial-number", "SN1")
	r.says("elsewhere", "serial-number", "SN2")
	product := "platform"
	for svc, parent := range map[string]string{"racked": "rack", "lost": "adrift"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: svc, ProductName: &product, ParentName: &parent, Match: anyMatch}, all, all, all, all, all)
		r.must(err)
		r.ids[svc] = c.ID
		r.hears(svc, "ucc-device-id", "d1", "serial-number=SN1")
		r.hears(svc, "ucc-device-id", "d2", "serial-number=SN2")
	}
	r.match()
	r.wantLink("its rack's location", "racked", "d1", "in-north by match")
	r.wantLink("outside its rack's location", "racked", "d2", "")
	r.wantLink("no location above it", "lost", "d1", "")
	r.wantFound("no location above it", "lost", "d1", storage.MatchNoLocation, 0)
	// Its rack gets a location, so it has a scope.
	north := "north"
	_, err := r.gw.MoveComponent(r.ctx, "", "adrift", storage.ComponentMove{LocationName: &north, Match: anyMatch}, all, all, all)
	r.must(err)
	r.match()
	r.wantLink("once its rack is placed", "lost", "d1", "in-north by match")
}

// A component that says one serial number while a person typed another is not
// one clear candidate: the record does not link, and says why.
func TestAComponentThatSaysTwoValuesNeverLinks(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.typed("codec", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.match()
	r.wantLink("the reported one", "cloud", "d1", "")
	r.wantLink("the typed one", "cloud", "d2", "")
	r.wantFound("the reported one", "cloud", "d1", storage.MatchDisagrees, 1)
	r.wantFound("the typed one", "cloud", "d2", storage.MatchDisagrees, 1)
	r.typed("codec", "serial-number", "SN1")
	r.match()
	r.wantLink("once they agree", "cloud", "d1", "codec by match")
	r.wantFound("once they agree", "cloud", "d2", storage.MatchNone, 0)
}

// A room matches through the components in it, which the same service just
// linked: the room ID came from the device's record, not from the room's own.
func TestASystemMatchesThroughItsMembers(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec", "panel", "shared"} {
		r.at(c, "", "")
		r.says(c, "serial-number", "SN-"+c)
	}
	r.system("auditorium", "", "codec", "panel", "shared")
	r.system("lobby", "", "shared")
	r.hears("cloud", "ucc-room-id", "r1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN-codec", "ucc-room-id=r1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN-panel", "ucc-room-id=r1")
	r.match()
	r.wantLink("two of its components say it", "cloud", "r1", "auditorium by match")
	if n := r.count(`select count(*) from manages_relationship r join manages_match m on m.relationship_id = r.id join manages_relationship p on p.id = m.proof_relationship_id
		where r.value = 'r1' and p.downstream_component_id is not null`); n != 1 {
		t.Errorf("the system's link names its proof on %d rows, want one", n)
	}
	// A component in two systems cannot say which of them the room is.
	r.hears("cloud", "ucc-room-id", "r2")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN-shared", "ucc-room-id=r2")
	r.match()
	r.wantLink("a component in two systems", "cloud", "r2", "")
	r.wantFound("a component in two systems", "cloud", "r2", storage.MatchSeveral, 2)
	// It leaves one of them, and the room is clear.
	r.must(r.gw.RemoveMember(r.ctx, "", "auditorium", "shared", all, all, all, all))
	r.match()
	r.wantLink("once it is in one", "cloud", "r2", "lobby by match")
}

// A link a person made is never moved, whatever the match finds; what it
// found is kept beside it.
func TestAMatchNeverTouchesALinkMadeByHand(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec-2", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("the match finds another", "cloud", "d1", "codec-2 by hand")
	r.wantFound("the match finds another", "cloud", "d1", storage.MatchMatched, 1)
	if n := r.count(`select count(*) from manages_relationship`); n != 1 {
		t.Errorf("%d relationships, want the one made by hand", n)
	}
}

// A link a match made stays when the match would say otherwise: moving it is
// a person's to decide.
func TestAMatchLinkStaysWhenTheMatchDisagrees(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	link := r.relationship("manages_relationship", "cloud", "d1")
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.wantLink("the serial number moved", "cloud", "d1", "codec-1 by match")
	if again := r.relationship("manages_relationship", "cloud", "d1"); again != link {
		t.Errorf("the link was made again")
	}
	r.wantFound("the serial number moved", "cloud", "d1", storage.MatchMatched, 1)
	if n := r.count(`select count(*) from service_record where candidate_ids = array[$1::uuid]`, r.ids["codec-2"]); n != 1 {
		t.Errorf("what the match finds now is kept on %d rows, want one", n)
	}
}

// Once a person ends a match link, the same record never matches the same
// thing again; another one still may.
func TestAPersonsEndIsNotUndoneByTheMatch(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("after a person ended it", "cloud", "d1", "")
	r.wantFound("after a person ended it", "cloud", "d1", storage.MatchUnlinked, 1)
	// Another component with the value is the only one left to match.
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.wantLink("another has it", "cloud", "d1", "codec-2 by match")
}

// A value that came in through a link never proves that link, so a wrong
// link cannot hold itself up, and neither can a ring of services.
func TestALinkIsNeverItsOwnProof(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud-a", "platform", "")
	r.at("cloud-b", "platform", "")
	r.at("codec", "", "")
	r.typed("codec", "serial-number", "SN1")
	r.hears("cloud-a", "ucc-device-id", "a1", "serial-number=SN1", "mac-address=02:00:00:00:00:01")
	r.match()
	r.hears("cloud-b", "ucc-device-id", "b1", "mac-address=02:00:00:00:00:01", "serial-number=SN1")
	r.match()
	r.wantLink("by its own serial number", "cloud-a", "a1", "codec by match")
	r.wantLink("by its own serial number", "cloud-b", "b1", "codec by match")
	// The codec no longer says it. Each service still says so of it, and
	// neither link may stand on the other.
	_, err := r.conn.Exec(r.ctx, `delete from match_value`)
	r.must(err)
	r.match()
	r.wantFound("with only its own value left", "cloud-a", "a1", storage.MatchMatched, 1)
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud-b", "b1"), allRelScopes()))
	r.match()
	r.wantFound("with only its own value left", "cloud-a", "a1", storage.MatchNone, 0)
}

// A link proven by another service's value says so, and is no proof once
// that link ends.
func TestAProofEndsWithItsLink(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	for _, s := range []string{"cloud-a", "cloud-b", "cloud-c"} {
		r.at(s, "platform", "")
	}
	r.at("codec", "", "")
	r.typed("codec", "serial-number", "SN1")
	mac := "mac-address=02:00:00:00:00:01"
	r.hears("cloud-a", "ucc-device-id", "a1", "serial-number=SN1", mac)
	r.match()
	r.hears("cloud-b", "ucc-device-id", "b1", mac) // proven by a1
	r.match()
	r.wantLink("by what cloud-a says", "cloud-b", "b1", "codec by match")
	if n := r.count(`select count(*) from manages_relationship r join manages_match m on m.relationship_id = r.id where r.value = 'b1' and m.proof_relationship_id = $1`,
		r.relationship("manages_relationship", "cloud-a", "a1")); n != 1 {
		t.Fatalf("b1 names a1 as its proof on %d rows, want one", n)
	}
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud-a", "a1"), allRelScopes()))
	// Only b1 says the address now, and b1 stood on a1.
	r.hears("cloud-c", "ucc-device-id", "c1", mac)
	r.match()
	r.wantLink("no sound proof left", "cloud-c", "c1", "")
	r.wantLink("b1 stays", "cloud-b", "b1", "codec by match")
}

// Landing a record that says what it said before writes nothing and marks
// nothing.
func TestAnUnchangedRecordWritesNothing(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "manufacturer=Acme")
	r.match()
	before := r.count(`select (select sum(xmin::text::bigint) from service_record) + (select sum(xmin::text::bigint) from service_record_field)`)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "manufacturer=Acme")
	r.says("codec", "serial-number", "SN1")
	if after := r.count(`select (select sum(xmin::text::bigint) from service_record) + (select sum(xmin::text::bigint) from service_record_field)`); after != before {
		t.Error("an unchanged record was written again")
	}
	if n := r.count(`select count(*) from match_due`); n != 0 {
		t.Errorf("an unchanged record left %d marks", n)
	}
}

// Only the fields some driver compares are kept, and those a person reads to
// tell what the thing is.
func TestOnlyComparedFieldsAreKept(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	fields, err := r.gw.ComparedRecordFields(r.ctx)
	r.must(err)
	want := map[string]bool{"serial-number": true, "mac-address": true, "ucc-room-id": true, "manufacturer": true, "model-number": true}
	if !maps.Equal(fields, want) {
		t.Fatalf("kept fields %v, want %v", fields, want)
	}
	r.at("codec", "", "")
	r.says("codec", "hostname", "codec.example")
	if n := r.count(`select count(*) from match_value`); n != 0 {
		t.Errorf("%d values kept that no driver compares", n)
	}
}

// A driver saved after the values were there matches on them: what each
// component already says is read when a field is first compared. Nothing kept
// says whether an outpost read that value or somebody pushed it, so the record
// waits until the outpost's next reading, which may say what the last did.
func TestADriverMatchesValuesFromBeforeItWasSaved(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.product("platform", matchingSpec)
	r.at("cloud", "platform", "")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantFound("a value from before", "cloud", "d1", storage.MatchTyped, 1)
	r.says("codec", "serial-number", "SN1")
	r.match()
	r.wantLink("read again", "cloud", "d1", "codec by match")
}

// A line that asks more than one thing holds only when all of it does.
func TestTheWholeLineHolds(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", strings.Replace(matchingSpec, `component[\"serial-number\"]"`,
		`component[\"serial-number\"] && record[\"manufacturer\"] == component[\"manufacturer\"]"`, 1))
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	for c, make := range map[string]string{"codec-1": "Acme", "codec-2": "Other"} {
		r.says(c, "serial-number", "SN1")
		r.says(c, "manufacturer", make)
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "manufacturer=Acme")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1", "manufacturer=Nobody")
	r.match()
	r.wantLink("serial number and make", "cloud", "d1", "codec-1 by match")
	r.wantLink("the make is another", "cloud", "d2", "")
}

// managingSpec is matchingSpec for a driver that can also send a command to
// each device it lists, through the same manages relationship its match makes.
var managingSpec = strings.Replace(strings.Replace(strings.Replace(matchingSpec, `"provides": [`,
	`"commands": [{"command_type": "device-reboot", "request": {"method": "POST", "path": "/devices/${arg.record}/reboot"}}],
	"provides": [`, 1),
	`"record_key": {"key": "ucc-device-id"}, "match": [`,
	`"record_key": {"key": "ucc-device-id"}, "operations": {"reboot": {"command": "device-reboot", "record": "$instance"}}, "match": [`, 1),
	`"polls"`, `"session": {}, "polls"`, 1)

// A match makes one manages relationship and nothing else (#3760): the same
// row lands the device's values and carries its commands, and no schedules row
// is made. A person who ends it writes one audit row, and it does not come back.
func TestOneMatchMakesOneManagesRelationship(t *testing.T) {
	t.Parallel()
	r := &matchRig{heardRig: newHeardRig(t)}
	r.product("platform", managingSpec)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	live := `select count(*) from manages_relationship where by = 'match' and value = 'd1' and upstream_instance = 'd1' and ended_at is null`
	if n := r.count(live); n != 1 {
		t.Fatalf("%d manages relationships, want one", n)
	}
	if n := r.count(`select count(*) from schedules_relationship`); n != 0 {
		t.Errorf("the match made %d schedules relationships, want none", n)
	}
	audits := r.count(`select count(*) from audit_log`)
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	if n := r.count(`select count(*) from audit_log`) - audits; n != 1 {
		t.Errorf("ending it wrote %d audit rows, want one", n)
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	if n := r.count(live); n != 0 {
		t.Errorf("%d manages relationships after a person ended the match", n)
	}
	if relationship.Audited(relationship.ByMatch) {
		t.Error("a match would be audited")
	}
}

// A match never closes a loop of managing components (#3760): a component that
// already manages the service, here by hand, is not made managed by it, as a
// person would be refused (409).
func TestAMatchNeverClosesALoopOfManagingComponents(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "codec", DownstreamKind: "component",
		Downstream: "cloud", Key: "ucc-device-id", Value: "the-cloud"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("a component that manages the service", "cloud", "d1", "")
	r.wantFound("a component that manages the service", "cloud", "d1", storage.MatchLoop, 1)
	r.wantReason("a component that manages the service", "cloud", "d1", "The component with serial number SN1 already manages this service, so this service does not manage it back")
	// Once the loop is gone, the match looks again and links it.
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "codec", "the-cloud"), allRelScopes()))
	r.match()
	r.wantLink("after the loop is gone", "cloud", "d1", "codec by match")
}
