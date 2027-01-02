package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The create that covers its own slots (#4147, ADR-4147). Someone who may
// create a system and its components at a place may fill that system's slots in
// the same create, with no update right. Each test below also tries to use that
// create to reach something the caller may not change.

// post sends body and returns the refusal's detail, with the status asked for.
func (f *slotRights) post(tok, method, path string, body any, status int) string {
	f.t.Helper()
	c := &apiClient{t: f.t, ctx: f.ctx, base: f.base}
	var out struct {
		Detail string `json:"detail"`
	}
	if raw := c.do(tok, method, path, body, status); len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			f.t.Fatal(err)
		}
	}
	return out.Detail
}

// everyWay refuses body by the single create, by the batch and by the batch's
// dry run, and fails unless all three say the same thing.
func (f *slotRights) everyWay(tok string, body map[string]any, status int) string {
	f.t.Helper()
	dry := batchOf(body)
	dry["validate_only"] = true
	one := f.refused(tok, "/systems", body, status, 1)
	for _, b := range []any{batchOf(body), dry} {
		if got := strings.TrimPrefix(f.refused(tok, "/systems:batchCreate", b, status, 1), "requests[0]: "); got != one {
			f.t.Errorf("the batch answers %q and the single create %q", got, one)
		}
	}
	return one
}

// existing makes, as the owner, a system with a component in its slot at a
// location, and returns their names.
func (f *slotRights) existing(name, location string) (string, string) {
	f.t.Helper()
	var made slotsCreatedSystem
	mustJSON(f.t, f.c.do(f.owner, http.MethodPost, "/systems", roomWithDisplay(map[string]any{"name": name, "location": location}), http.StatusCreated), &made)
	return made.Name, made.Components[0].Component
}

// TestDeployAtALocationCreatesAWholeSystem: Deploy at one location is enough
// to create a system there with its components in its slots, by the single
// create, the batch and the dry run. Each piece leaves its audit row, written
// in the same transaction as the piece, under the caller's name.
func TestDeployAtALocationCreatesAWholeSystem(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	for name, as := range map[string][]grant{
		"deploy at the location":         {f.at("deploy", "hq")},
		"create alone, no update at all": {f.at("sr-syscr", "hq"), f.at("sr-compcr", "hq")},
		"create here, update elsewhere":  {everywhere("sr-syscr"), everywhere("sr-compcr"), f.at("sr-sysup", "annex"), f.at("sr-compup", "annex")},
	} {
		tok := f.who(as...)
		var one slotsCreatedSystem
		mustJSON(t, c.do(tok, http.MethodPost, "/systems", roomWithDisplay(nil), http.StatusCreated), &one)
		if len(one.Components) != 1 || one.Components[0].Slot != "screen" || len(one.EmptySlots) != 0 {
			t.Fatalf("%s: made %+v, want one component in the screen slot", name, one)
		}
		if n := f.count(`select count(*) from slot_fill where system_id = $1::uuid`, one.ID); n != 1 {
			t.Errorf("%s: %d slots filled, want 1", name, n)
		}
		// The audit rows of the three writes, each written by the transaction
		// that wrote the row it is about.
		component := one.Components[0].ComponentID
		for what, n := range map[string]int{
			"system":    f.count(`select count(*) from audit_log a join system s on s.id::text = a.resource_id where s.id = $1::uuid and a.resource = 'system' and a.verb = 'create' and a.actor_user_id is not null and a.xmin = s.xmin`, one.ID),
			"component": f.count(`select count(*) from audit_log a join component c on c.id::text = a.resource_id where c.id = $1::uuid and a.resource = 'component' and a.verb = 'create' and a.actor_user_id is not null and a.xmin = c.xmin`, component),
			"slot":      f.count(`select count(*) from audit_log a join slot_fill f on f.slot_id::text = a.resource_id where f.system_id = $1::uuid and a.resource = 'slot_fill' and a.verb = 'update' and a.actor_user_id is not null and a.xmin = f.xmin`, one.ID),
		} {
			if n != 1 {
				t.Errorf("%s: %d audit rows for the %s in its own transaction, want 1", name, n, what)
			}
		}
		dry := batchOf(roomWithDisplay(nil), roomWithDisplay(nil))
		dry["validate_only"] = true
		before := f.rows()
		c.do(tok, http.MethodPost, "/systems:batchCreate", dry, http.StatusOK)
		if n := f.rows(); n != before {
			t.Errorf("%s: a dry run left %d rows", name, n-before)
		}
		c.do(tok, http.MethodPost, "/systems:batchCreate", batchOf(roomWithDisplay(nil), roomWithDisplay(nil)), http.StatusCreated)
	}
}

// TestTheCreateGivesNoRightOverItAfterwards: a person who may create and not
// update may not go on to change the system they made, its slots or its components, nor anything that was
// there before. The right was the create's, not theirs.
func TestTheCreateGivesNoRightOverItAfterwards(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	f.existing("old", "hq")
	oldSystem := entityID(t, f.c, f.owner, "/systems", "old")
	tok := f.who(everywhere("sr-syscr"), everywhere("sr-compcr"))
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	var made slotsCreatedSystem
	mustJSON(t, c.do(tok, http.MethodPost, "/systems", roomWithDisplay(map[string]any{"name": "mine"}), http.StatusCreated), &made)
	var fill string
	if err := f.conn.QueryRow(f.ctx, `select m.upstream_component_id::text from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id where f.system_id = $1::uuid`, oldSystem).Scan(&fill); err != nil {
		t.Fatal(err)
	}
	mine := made.Components[0].Component
	for _, sys := range []string{made.ID, oldSystem} {
		f.post(tok, http.MethodPatch, "/systems/"+sys, map[string]any{"label": "Changed"}, http.StatusForbidden)
		f.post(tok, http.MethodPut, "/systems/"+sys+"/properties/serial-number", map[string]any{"value": "X1"}, http.StatusForbidden)
		f.post(tok, http.MethodDelete, "/systems/"+sys+"/slots/screen/assignments/"+mine, nil, http.StatusForbidden)
		for _, component := range []string{mine, fill} {
			f.post(tok, http.MethodPut, "/systems/"+sys+"/slots/screen/assignments/"+component, nil, http.StatusForbidden)
		}
	}
	for _, component := range []string{mine, fill} {
		f.post(tok, http.MethodPatch, "/components/"+component, map[string]any{"label": "Changed"}, http.StatusForbidden)
		f.post(tok, http.MethodPut, "/components/"+component+"/properties/serial-number", map[string]any{"value": "X1"}, http.StatusForbidden)
	}
}

// TestASlotOfACreateTakesNoExistingComponent: a slot of a create names a
// product and never a component. The name or the id of a component that exists
// is answered as one that does not, whether or not the caller may see it, and
// the component stays where it was.
func TestASlotOfACreateTakesNoExistingComponent(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	_, seen := f.existing("here", "hq")
	_, hidden := f.existing("there", "annex")
	id := func(name string) string {
		var out string
		if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = $1`, name).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	tok := f.who(f.at("deploy", "hq"))
	fills := `select count(*) from slot_fill`
	before := f.count(fills)
	as := func(choice map[string]any, name string) string {
		got := f.everyWay(tok, roomWithDisplay(map[string]any{"slots": map[string]any{"screen": choice}}), http.StatusUnprocessableEntity)
		return strings.ReplaceAll(got, name, "NAME")
	}
	missing := as(map[string]any{"product": "no-such"}, "no-such")
	for _, name := range []string{seen, hidden, id(seen), id(hidden)} {
		if got := as(map[string]any{"product": name}, name); got != missing {
			t.Errorf("a component's name as the product answers %q, a missing product %q", got, missing)
		}
		as(map[string]any{"product": "rights-screen", "component": name}, name)
	}
	if n := f.count(fills); n != before {
		t.Errorf("%d slots filled, want the %d there were", n, before)
	}
}

// TestAParentKeepsItsOwnCheck: a system the caller may read but not create
// under is refused by name of the right, and one they may not see answers what
// one that does not exist answers. A parent they may create under still takes a
// child, and is itself left as it was.
func TestAParentKeepsItsOwnCheck(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	f.existing("seen", "annex")
	f.existing("ours", "hq")
	// A label someone typed: a generated one follows the systems beside it, on
	// a create without components too.
	f.c.do(f.owner, http.MethodPatch, "/systems/ours", map[string]any{"label": "Ours"}, http.StatusOK)
	tok := f.who(f.at("deploy", "hq"), f.at("viewer", "annex"))
	blind := f.who(f.at("deploy", "hq"))
	if got := f.everyWay(tok, roomWithDisplay(map[string]any{"member_of": "seen"}), http.StatusForbidden); !strings.Contains(got, "system:update") {
		t.Errorf("a system the caller may only read answers %q", got)
	}
	hidden := f.everyWay(blind, roomWithDisplay(map[string]any{"member_of": "seen"}), http.StatusNotFound)
	if missing := f.everyWay(blind, roomWithDisplay(map[string]any{"member_of": "no-such"}), http.StatusNotFound); hidden != missing {
		t.Errorf("a hidden parent answers %q and a missing one %q", hidden, missing)
	}
	// A batch whose first row is allowed gives its second no way to the parent.
	mixed := batchOf(map[string]any{"name": "first", "standard_id": "rights-room", "location": "hq"}, roomWithDisplay(map[string]any{"member_of": "seen"}))
	if got := f.refused(tok, "/systems:batchCreate", mixed, http.StatusForbidden, 1); !strings.HasPrefix(got, "requests[1]: ") {
		t.Errorf("a later row under a parent out of reach answers %q", got)
	}
	parent := `select md5(string_agg(s::text, ',')) from system s where s.name = 'ours'`
	var before, after string
	if err := f.conn.QueryRow(f.ctx, parent).Scan(&before); err != nil {
		t.Fatal(err)
	}
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	c.do(tok, http.MethodPost, "/systems", roomWithDisplay(map[string]any{"member_of": "ours"}), http.StatusCreated)
	if err := f.conn.QueryRow(f.ctx, parent).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Error("creating a child changed its parent's row")
	}
}

// TestABatchRowMayUseAnEarlierRow: a row may sit under a system an earlier row
// makes, since that system is the create's own. It may not name a component an
// earlier row made, and a batch refused at its last row leaves nothing.
func TestABatchRowMayUseAnEarlierRow(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	tok := f.who(f.at("deploy", "hq"))
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	c.do(tok, http.MethodPost, "/systems:batchCreate", batchOf(
		roomWithDisplay(map[string]any{"name": "floor"}),
		roomWithDisplay(map[string]any{"name": "bay", "member_of": "floor"})), http.StatusCreated)
	taken := batchOf(roomWithDisplay(map[string]any{"name": "north"}),
		roomWithDisplay(map[string]any{"name": "south", "slots": map[string]any{"screen": map[string]any{"product": "rights-screen-3"}}}))
	if got := f.refused(tok, "/systems:batchCreate", taken, http.StatusUnprocessableEntity, 1); !strings.HasPrefix(got, "requests[1]: ") {
		t.Errorf("a row that names an earlier row's component answers %q", got)
	}
	away := batchOf(roomWithDisplay(map[string]any{"name": "north"}), roomWithDisplay(map[string]any{"name": "south", "member_of": "north", "location": "annex"}))
	if got := f.refused(tok, "/systems:batchCreate", away, http.StatusUnprocessableEntity, 1); !strings.HasPrefix(got, "requests[1]: ") {
		t.Errorf("a child of an earlier row at a hidden location answers %q", got)
	}
}

// TestAMatchingComponentStillNeedsTheUpdates: a product whose driver matches
// what it reports to components and systems reaches rows the create did not
// make. It still takes both update rights over where it matches.
func TestAMatchingComponentStillNeedsTheUpdates(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	matchingDisplay(f)
	f.existing("old", "hq")
	body := roomWithDisplay(map[string]any{"slots": map[string]any{"screen": map[string]any{"product": "matcher"}}})
	if got := f.everyWay(f.who(everywhere("sr-syscr"), everywhere("sr-compcr")), body, http.StatusForbidden); !strings.Contains(got, "component:update and system:update") {
		t.Errorf("a matching product answers %q, want both updates named", got)
	}
	if got := f.everyWay(f.who(everywhere("sr-sys"), everywhere("sr-compcr")), body, http.StatusForbidden); !strings.Contains(got, "component:update") || strings.Contains(got, "system:update") {
		t.Errorf("with system:update alone it answers %q, want component:update named", got)
	}
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	c.do(f.who(everywhere("deploy")), http.MethodPost, "/systems", body, http.StatusCreated)
	c.do(f.who(f.at("deploy", "hq")), http.MethodPost, "/systems", body, http.StatusCreated)
}

// matchingDisplay makes a display product whose driver matches the records it
// reports to components by serial number.
func matchingDisplay(f *slotRights) {
	f.t.Helper()
	f.c.do(f.owner, http.MethodPost, "/drivers", map[string]any{"name": "matcher", "label": "Matcher", "spec": map[string]any{
		"version": 1, "transport": "https", "inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls": []map[string]any{{"name": "devices", "schedule": map[string]any{"every": "30s"}, "records": "devices", "request": map[string]any{"path": "/devices"},
			"record_key": map[string]any{"key": "ucc-device-id", "extract": map[string]any{"jsonpath": "id"}},
			"emits":      []map[string]any{{"name": "serial-number", "extract": map[string]any{"jsonpath": "sn"}}}}},
		"provides": []map[string]any{{"type": "manages", "instances": "records", "for": "component",
			"record_key": map[string]any{"key": "ucc-device-id"}, "match": []string{`record["serial-number"] == component["serial-number"]`}}}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "matcher", "label": "Matcher", "kind": "device", "component_type": "display", "driver_id": "matcher"}, http.StatusCreated)
}

// TestEachHalfOfTheCreateIsStillAsked: a location outside the role answers what
// one that does not exist answers, and create on one of the two kinds is not
// create on the other. Reads and endpoints are still asked too.
func TestEachHalfOfTheCreateIsStillAsked(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	deploy := f.who(f.at("deploy", "hq"))
	outside := f.everyWay(deploy, roomWithDisplay(map[string]any{"location": "annex"}), http.StatusUnprocessableEntity)
	if missing := f.everyWay(deploy, roomWithDisplay(map[string]any{"location": "no-such"}), http.StatusUnprocessableEntity); outside != missing {
		t.Errorf("a location outside the role answers %q and a missing one %q", outside, missing)
	}
	seen := f.who(f.at("deploy", "hq"), f.at("viewer", "annex"))
	readable := f.everyWay(seen, roomWithDisplay(map[string]any{"location": "annex"}), http.StatusForbidden)
	plain := f.post(seen, http.MethodPost, "/systems", map[string]any{"standard_id": "rights-room", "location": "annex"}, http.StatusForbidden)
	if readable != plain {
		t.Errorf("a location the caller may only read answers %q with components and %q without", readable, plain)
	}
	if got := f.everyWay(f.who(f.at("sr-syscr", "hq")), roomWithDisplay(nil), http.StatusForbidden); !strings.Contains(got, "also needs component:create") {
		t.Errorf("system create alone answers %q, want component:create named", got)
	}
	// Without system:create the route itself refuses.
	f.everyWay(f.who(f.at("sr-sysread", "hq"), f.at("sr-comp", "hq")), roomWithDisplay(nil), http.StatusForbidden)
	if got := f.everyWay(f.who(f.at("deploy", "hq"), f.at("sr-syscr", "annex")), roomWithDisplay(map[string]any{"location": "annex"}), http.StatusForbidden); !strings.Contains(got, "also needs component:create") {
		t.Errorf("system create at a location without component create there answers %q", got)
	}
	if got := f.everyWay(f.who(f.at("sr-compcr", "annex"), f.at("sr-syscr", "hq")), roomWithDisplay(nil), http.StatusForbidden); !strings.Contains(got, "also needs component:create") {
		t.Errorf("component create at another location answers %q", got)
	}
}

// TestASecretAndAnOutpostKeepTheirOwnChecks: attaching a component of the
// create names a secret and an outpost that exist already, so each still takes
// its own right. A secret the caller may not see answers what a missing one
// answers.
func TestASecretAndAnOutpostKeepTheirOwnChecks(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	attach := func(outpost, secret string) map[string]any {
		return roomWithDisplay(map[string]any{"outpost": outpost, "slots": map[string]any{"screen": map[string]any{
			"product": "rights-screen", "attach": []map[string]string{{"host": "10.30.0.7", "community": secret}}}}})
	}
	places := []grant{f.at("sr-syscr", "hq"), f.at("sr-compcr", "hq")}
	noBind := f.who(append(places, everywhere("sr-endpoint"))...)
	if got := f.everyWay(noBind, attach("edge-1", "std-comm"), http.StatusForbidden); !strings.Contains(got, "secret:bind") {
		t.Errorf("a secret the caller may not bind answers %q, want secret:bind named", got)
	}
	deploy := f.who(f.at("deploy", "hq"))
	a := strings.ReplaceAll(f.everyWay(deploy, attach("edge-1", "std-comm"), http.StatusUnprocessableEntity), "std-comm", "NAME")
	b := strings.ReplaceAll(f.everyWay(deploy, attach("edge-1", "no-such"), http.StatusUnprocessableEntity), "no-such", "NAME")
	if a != b {
		t.Errorf("a secret the caller may not see answers %q and a missing one %q", a, b)
	}
	// An admin-only secret is seen where the caller's admin role applies (#4501).
	sealed := true
	if _, err := f.gw.CreateSecret(f.ctx, "", storage.SecretSpec{Name: "hq-comm", SecretType: "snmp-community", OwnerKind: "location", OwnerName: ptr("hq"),
		AdminSensitive: &sealed, Fields: map[string]string{"community": "public"}}, scope.Set{All: true}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	user := append(places, everywhere("sr-endpoint"), everywhere("sr-bind"), everywhere("viewer"))
	elsewhere := f.who(append(slices.Clone(user), f.at("admin", "annex"))...)
	a = strings.ReplaceAll(f.everyWay(elsewhere, attach("edge-1", "hq-comm"), http.StatusUnprocessableEntity), "hq-comm", "NAME")
	if a != b {
		t.Errorf("an admin-only secret outside the caller's admin role answers %q and a missing one %q", a, b)
	}
	(&apiClient{t: t, ctx: f.ctx, base: f.base}).do(f.who(append(slices.Clone(user), f.at("admin", "hq"))...), http.MethodPost, "/systems", attach("edge-1", "hq-comm"), http.StatusCreated)
	// An outpost that is not there refuses the whole create.
	f.everyWay(f.who(append(places, everywhere("sr-endpoint"), everywhere("sr-bind"))...), attach("no-such", "std-comm"), http.StatusUnprocessableEntity)
	if got := f.everyWay(f.who(places...), attach("edge-1", "std-comm"), http.StatusForbidden); !strings.Contains(got, "endpoint:create") {
		t.Errorf("attaching without endpoint:create answers %q", got)
	}
}

// TestTheSameCreateTwiceTouchesNothing: creates carry no request key, so the
// same create sent again is a second create. With a name it is refused, and
// what the first one made is left alone. It never becomes an update.
func TestTheSameCreateTwiceTouchesNothing(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	tok := f.who(f.at("deploy", "hq"))
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	body := roomWithDisplay(map[string]any{"name": "twice"})
	c.do(tok, http.MethodPost, "/systems", body, http.StatusCreated)
	state := func() string {
		var out string
		if err := f.conn.QueryRow(f.ctx, `select (select md5(string_agg(s::text, ',' order by id)) from system s)
			|| (select md5(string_agg(a::text, ',' order by id)) from slot_fill a)
			|| (select count(*) from audit_log)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := state()
	f.everyWay(tok, body, http.StatusConflict)
	if after := state(); after != before {
		t.Error("sending a named create twice changed what the first one made")
	}
	f.refused(tok, "/systems:batchCreate", batchOf(roomWithDisplay(map[string]any{"name": "again"}), roomWithDisplay(map[string]any{"name": "again"})), http.StatusConflict, 1)
}
