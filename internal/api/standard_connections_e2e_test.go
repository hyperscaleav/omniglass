package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The connections a standard declares (#3809), driven as an integrator would:
// declare them on the standard, fill the slots of a system built from it, and
// read what the system has.

type sysConnWire struct {
	RelationshipID string `json:"relationship_id"`
	Kind           string `json:"kind"`
	Source         string `json:"source"`
	State          string `json:"state"`
	Change         string `json:"change"`
	From, To       struct {
		Component struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"component"`
		Slot string `json:"slot"`
		Port string `json:"port"`
	}
	ExpectedFromPort string `json:"expected_from_port"`
	BlockedBy        *struct {
		Name string `json:"name"`
	} `json:"blocked_by"`
}

func (w sysConnWire) String() string {
	s := fmt.Sprintf("%s:%s>%s %s %s", w.From.Component.Name, w.From.Port, w.To.Component.Name, w.Source, w.State)
	if w.Change != "" {
		s += " " + w.Change
	}
	if w.ExpectedFromPort != "" {
		s += " wants " + w.ExpectedFromPort
	}
	if w.BlockedBy != nil {
		s += " blocked by " + w.BlockedBy.Name
	}
	return s
}

// wiringE2E is a standard with a PDU, a codec and a display, the codec powered
// from the PDU's outlet 1 and the display from outlet 2, and one system built
// from it.
type wiringE2E struct {
	*staffingFixture
	ids map[string]string
}

const wiredStandard = "/standards/local/huddle"

func newWiringE2E(t *testing.T) *wiringE2E {
	f := &wiringE2E{staffingFixture: newStaffingFixture(t), ids: map[string]string{}}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	for _, r := range []string{
		`insert into role (name, official, permissions, inherits) values ('component-editor', false, '{"component:read,update"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('component-commander', false, '{"component:read","command:issue"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('system-editor', false, '{"system:read,update"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('system-reader', false, '{"system:read"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('wirer-without-commands', false, '{"system:create,read,update","component:create,read,update","standard:read","product:read","location:read"}', '{}')`,
	} {
		if _, err := conn.Exec(f.ctx, r); err != nil {
			t.Fatalf("insert role: %v", err)
		}
	}
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	for _, s := range []string{"pdu", "codec", "display"} {
		f.c.do(f.owner, http.MethodPatch, wiredStandard+"/slots/"+s, map[string]any{}, http.StatusOK)
	}
	f.declare("power-cord", "pdu", "1", "codec")
	f.declare("power-cord", "pdu", "2", "display")
	f.system("huddle-a")
	for _, c := range []string{"pdu-1", "codec-1", "display-1"} {
		f.add(c)
	}
	return f
}

func (f *wiringE2E) declare(kind, from, port, to string) string {
	f.t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	mustJSON(f.t, f.c.do(f.owner, http.MethodPost, wiredStandard+"/connections",
		map[string]any{"kind": kind, "from_slot": from, "from_port": port, "to_slot": to}, http.StatusCreated), &out)
	return out.ID
}

func (f *wiringE2E) system(name string) {
	f.t.Helper()
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": name, "standard_id": "huddle"}, http.StatusCreated)
	f.ids[name] = entityID(f.t, f.c, f.owner, "/systems", name)
}

func (f *wiringE2E) add(component string) {
	f.t.Helper()
	f.component(component, f.display)
	f.ids[component] = entityID(f.t, f.c, f.owner, "/components", component)
}

func assignPath(system, slot, component string) string {
	return "/systems/" + system + "/slots/" + slot + "/assignments/" + component
}

func (f *wiringE2E) fill(tok, system, slot, component string) {
	f.t.Helper()
	f.c.do(tok, http.MethodPut, assignPath(system, slot, component), nil, http.StatusNoContent)
}

func (f *wiringE2E) on(system string) []string {
	f.t.Helper()
	var w struct {
		Connections []sysConnWire `json:"connections"`
	}
	mustJSON(f.t, f.c.do(f.owner, http.MethodGet, "/systems/"+system+"/connections", nil, http.StatusOK), &w)
	var out []string
	for _, c := range w.Connections {
		out = append(out, c.String())
	}
	slices.Sort(out)
	return out
}

// cables is every live connection with what claims it.
func (f *wiringE2E) cables() []string {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	rows, err := conn.Query(f.ctx, `select a.name || ':' || coalesce(c.from_port, '') || '>' || b.name || ' ' ||
			coalesce((select string_agg(m.source || coalesce('@' || s.name, ''), ',' order by m.source, s.name)
				from connection_claim m left join system s on s.id = m.system_id where m.connection_id = c.id), '')
		from connection_relationship c join component a on a.id = c.from_component_id join component b on b.id = c.to_component_id
		where c.ended_at is null order by 1`)
	if err != nil {
		f.t.Fatalf("cables: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatalf("cables: %v", err)
	}
	return out
}

func wantList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s =\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestFillingTheSlotsMakesTheDeclaredConnectionsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	wantList(t, "cables with one end filled", f.cables())
	f.fill(f.owner, "huddle-a", "display", "display-1")
	wantList(t, "cables", f.cables(), "pdu-1:2>display-1 standard@huddle-a")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	wantList(t, "the system", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:2>display-1 from_standard connected")
	// Filling a slot it already fills changes nothing.
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	if n := f.count(`select count(*) from connection_relationship`); n != 2 {
		t.Errorf("connections = %d, want 2", n)
	}
	// Each is audited with the person who filled the slot.
	if n := f.count(`select count(*) from audit_log where resource = 'relationship' and verb = 'create'`); n != 2 {
		t.Errorf("audit rows for the connections = %d, want 2", n)
	}
}

// Making a connection takes system:update, and component:update and
// command:issue on both ends. A person short of one is told which component and
// which right, and nothing of the fill is done.
func TestWhoMayFillASlotThatBringsAConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	editSystem := grant{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]}
	at := func(role, comp string) grant { return grant{role: role, scopeKind: "component", scopeID: f.ids[comp]} }
	edit := func(c string) grant { return at("component-editor", c) }
	cmd := func(c string) grant { return at("component-commander", c) }
	for name, c := range map[string]struct {
		grants []grant
		says   string
	}{
		"no update on the display":  {[]grant{editSystem, cmd("display-1"), at("viewer", "display-1"), edit("pdu-1"), cmd("pdu-1")}, "component:update"},
		"no command on the display": {[]grant{editSystem, edit("display-1"), edit("pdu-1"), cmd("pdu-1")}, "command:issue on display-1"},
		"no update on the PDU":      {[]grant{editSystem, edit("display-1"), cmd("display-1"), cmd("pdu-1")}, "component:update on pdu-1"},
		"no command on the PDU":     {[]grant{editSystem, edit("display-1"), cmd("display-1"), edit("pdu-1")}, "command:issue on pdu-1"},
		"read only on the PDU":      {[]grant{editSystem, edit("display-1"), cmd("display-1"), at("viewer", "pdu-1")}, "command:issue on pdu-1, component:update on pdu-1"},
		"nothing on the PDU":        {[]grant{editSystem, edit("display-1"), cmd("display-1")}, "command:issue on pdu-1, component:update on pdu-1"},
	} {
		tok := userWithGrants(t, f.ctx, f.dsn, strings.ReplaceAll(name, " ", "-"), c.grants)
		st, raw := f.c.send(tok, http.MethodPut, assignPath("huddle-a", "display", "display-1"), nil)
		if st != http.StatusForbidden || !strings.Contains(string(raw), c.says) || strings.Contains(string(raw), f.ids["pdu-1"]) {
			t.Errorf("%s = %d %s, want a 403 saying %q", name, st, raw, c.says)
		}
		if n := f.count(`select (select count(*) from slot_fill) + (select count(*) from connection_relationship) + (select count(*) from membership_relationship)`); n != 2 {
			t.Fatalf("%s left something behind: fills, connections and members = %d, want the PDU's 2", name, n)
		}
	}
	both := userWithGrants(t, f.ctx, f.dsn, "holds-both", []grant{editSystem, edit("display-1"), cmd("display-1"), edit("pdu-1"), cmd("pdu-1")})
	f.fill(both, "huddle-a", "display", "display-1")
	wantList(t, "cables", f.cables(), "pdu-1:2>display-1 standard@huddle-a")
}

// A role at a location that holds only one of the two ends is short of the
// other.
func TestARoleAtALocationHoldingOneEndCannotWireOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	for _, l := range []string{"here", "there"} {
		f.count(`with l as (insert into location (name, location_type) select '` + l + `', id from location_type order by name limit 1 returning 1) select count(*) from l`)
	}
	f.count(`with u as (update component set location_id = (select id from location where name = case when component.name = 'pdu-1' then 'there' else 'here' end) returning 1) select count(*) from u`)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	here := entityID(t, f.c, f.owner, "/locations", "here")
	tok := userWithGrants(t, f.ctx, f.dsn, "here-only", []grant{
		{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "component-editor", scopeKind: "location", scopeID: here},
		{role: "component-commander", scopeKind: "location", scopeID: here},
	})
	st, raw := f.c.send(tok, http.MethodPut, assignPath("huddle-a", "display", "display-1"), nil)
	if st != http.StatusForbidden || !strings.Contains(string(raw), "command:issue on pdu-1, component:update on pdu-1") {
		t.Fatalf("a location holding the display alone = %d %s, want a 403 naming the PDU", st, raw)
	}
}

// Unassigning leaves the cable. Filling the position again moves this system's
// claim, and the cable nobody claims any more ends.
func TestARefillMovesTheSystemsClaimOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "display", "display-1")
	f.add("display-2")
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", "display", "display-1"), nil, http.StatusNoContent)
	wantList(t, "cables once the display is unassigned", f.cables(), "pdu-1:2>display-1 standard@huddle-a")
	f.fill(f.owner, "huddle-a", "display", "display-2")
	wantList(t, "cables once it is filled again", f.cables(), "pdu-1:2>display-2 standard@huddle-a")
}

// One PDU and one codec serve both halves of a divisible system. Refilling a
// half leaves the other half's connection in place.
func TestRefillingOneHalfLeavesTheSharedConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.system("huddle-b")
	f.add("codec-2")
	for _, sys := range []string{"huddle-a", "huddle-b"} {
		f.fill(f.owner, sys, "pdu", "pdu-1")
		f.fill(f.owner, sys, "codec", "codec-1")
	}
	wantList(t, "one cable, two claims", f.cables(), "pdu-1:1>codec-1 standard@huddle-a,standard@huddle-b")
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", "codec", "codec-1"), nil, http.StatusNoContent)
	f.fill(f.owner, "huddle-a", "codec", "codec-2")
	wantList(t, "after half A is refilled", f.cables(),
		"pdu-1:1>codec-1 standard@huddle-b", "pdu-1:1>codec-2 standard@huddle-a")
	wantList(t, "half B", f.on("huddle-b"), "pdu-1:1>codec-1 from_standard connected")
}

// Editing the standard writes nothing to a built system. The system shows what
// the standard now expects, and applying it moves the cable.
func TestEditingAStandardChangesNoSystemUntilAppliedOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	var list struct {
		Connections []struct {
			ID string `json:"id"`
			To struct {
				Slot string `json:"slot"`
			} `json:"to"`
		} `json:"connections"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, wiredStandard+"/connections", nil, http.StatusOK), &list)
	toCodec := list.Connections[0].ID
	f.c.do(f.owner, http.MethodPatch, wiredStandard+"/connections/"+toCodec, map[string]any{"from_port": "7"}, http.StatusOK)
	wantList(t, "cables after the edit", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	wantList(t, "the system after the edit", f.on("huddle-a"), "pdu-1:1>codec-1 from_standard to_apply change wants 7")

	viewer := userWithGrants(t, f.ctx, f.dsn, "huddle-only", []grant{{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "component-editor", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	if st, raw := f.c.send(viewer, http.MethodPost, "/systems/huddle-a:applyConnections", nil); st != http.StatusForbidden || !strings.Contains(string(raw), "pdu-1") {
		t.Errorf("apply without rights = %d %s, want a 403 naming pdu-1", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	f.c.do(f.owner, http.MethodPost, "/systems/huddle-a:applyConnections", nil, http.StatusOK)
	wantList(t, "cables once applied", f.cables(), "pdu-1:7>codec-1 standard@huddle-a")

	// A new declaration shows the same way, and a withdrawn one leaves the cable.
	f.fill(f.owner, "huddle-a", "display", "display-1")
	f.declare("network-link", "codec", "ge1", "display")
	wantList(t, "a new declaration", f.on("huddle-a"),
		"codec-1:ge1>display-1 from_standard to_apply add", "pdu-1:2>display-1 from_standard connected", "pdu-1:7>codec-1 from_standard connected")
	f.c.do(f.owner, http.MethodDelete, wiredStandard+"/connections/"+toCodec, nil, http.StatusNoContent)
	if n := f.count(`select count(*) from connection_relationship where ended_at is null`); n != 2 {
		t.Errorf("cables after a declaration is withdrawn = %d, want 2", n)
	}
}

// A cable made by hand the standard declares is taken up; one on another outlet
// reads as changed here; one the standard does not declare as added here; and an
// input another component holds blocks the line, leaving the fill to succeed.
func TestWhereAConnectionComesFromOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	connect := func(kind, up, port, down string) {
		f.c.do(f.owner, http.MethodPost, "/relationships", connectBody(kind, up, port, down), http.StatusCreated)
	}
	connect("power-cord", "pdu-1", "2", "display-1")
	connect("power-cord", "pdu-1", "6", "codec-1")
	connect("network-link", "codec-1", "ge3", "display-1")
	for _, s := range [][2]string{{"pdu", "pdu-1"}, {"codec", "codec-1"}, {"display", "display-1"}} {
		f.fill(f.owner, "huddle-a", s[0], s[1])
	}
	wantList(t, "the system", f.on("huddle-a"),
		"codec-1:ge3>display-1 added_here connected",
		"pdu-1:2>display-1 from_standard connected",
		"pdu-1:6>codec-1 changed_here connected wants 1")
	wantList(t, "cables", f.cables(), "codec-1:ge3>display-1 hand",
		"pdu-1:2>display-1 hand,standard@huddle-a", "pdu-1:6>codec-1 hand")
}

// A component the caller cannot open is named on the system, with no id.
func TestASystemsConnectionsNameAHiddenEndOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	tok := userWithGrants(t, f.ctx, f.dsn, "huddle-reader", []grant{
		{role: "system-reader", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "viewer", scopeKind: "component", scopeID: f.ids["display-1"]},
	})
	raw := f.c.do(tok, http.MethodGet, "/systems/huddle-a/connections", nil, http.StatusOK)
	var w struct {
		Connections []sysConnWire `json:"connections"`
	}
	mustJSON(t, raw, &w)
	if len(w.Connections) != 1 || w.Connections[0].From.Component.Name != "pdu-1" {
		t.Fatalf("connections = %s", raw)
	}
	for _, c := range []string{"pdu-1", "codec-1"} {
		f.c.do(tok, http.MethodGet, "/components/"+c, nil, http.StatusNotFound)
		if strings.Contains(string(raw), f.ids[c]) {
			t.Errorf("the answer carries the id of %s, which the reader cannot open: %s", c, raw)
		}
	}
	// A port is a fact about the end it is on (ADR-4472).
	if strings.Contains(string(raw), `_port`) || strings.Contains(string(raw), `"port"`) {
		t.Errorf("the answer carries a port of an end the reader cannot open: %s", raw)
	}
}

// Both ends filled at the same moment still make the connection, once.
func TestTwoFillsAtTheSameMomentOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	for i := range 6 {
		sys := fmt.Sprintf("race-%d", i)
		pdu, codec := fmt.Sprintf("pdu-%d", i+10), fmt.Sprintf("codec-%d", i+10)
		f.system(sys)
		f.add(pdu)
		f.add(codec)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for j, s := range [][2]string{{"pdu", pdu}, {"codec", codec}} {
			wg.Go(func() { codes[j], _ = f.c.send(f.owner, http.MethodPut, assignPath(sys, s[0], s[1]), nil) })
		}
		wg.Wait()
		if codes[0] != http.StatusNoContent || codes[1] != http.StatusNoContent {
			t.Fatalf("%s: fills = %v", sys, codes)
		}
		wantList(t, sys, f.on(sys), pdu+":1>"+codec+" from_standard connected")
	}
	// And two systems sharing both ends make one cable with two claims.
	f.system("huddle-b")
	for _, sys := range []string{"huddle-a", "huddle-b"} {
		f.fill(f.owner, sys, "pdu", "pdu-1")
	}
	var wg sync.WaitGroup
	for _, sys := range []string{"huddle-a", "huddle-b"} {
		wg.Go(func() { f.c.send(f.owner, http.MethodPut, assignPath(sys, "codec", "codec-1"), nil) })
	}
	wg.Wait()
	if n := f.count(`select count(*) from connection_claim m join connection_relationship c on c.id = m.connection_id where c.to_component_id = $1`, f.ids["codec-1"]); n != 2 {
		t.Errorf("claims on the shared cable = %d, want 2", n)
	}
}

// A system created with its components is wired the same way, and refused the
// same way.
func TestASystemCreatedWithItsComponentsIsWiredOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	slots := map[string]any{"pdu": map[string]any{"product": f.display}, "codec": map[string]any{"product": f.display}}
	body := map[string]any{"name": "huddle-c", "standard_id": "huddle", "slots": slots}
	// Everything a create takes, and update on components, but no commands.
	noCommand := userWithGrants(t, f.ctx, f.dsn, "creates-without-commands", []grant{{role: "wirer-without-commands", scopeKind: "all"}})
	st, raw := f.c.send(noCommand, http.MethodPost, "/systems", body)
	if st != http.StatusForbidden || !strings.Contains(string(raw), "command:issue on ") {
		t.Errorf("create without command:issue = %d %s, want a 403 naming it", st, raw)
	}
	if n := f.count(`select count(*) from system where name = 'huddle-c'`); n != 0 {
		t.Fatalf("the refused create left the system behind")
	}
	f.c.do(f.owner, http.MethodPost, "/systems", body, http.StatusCreated)
	got := f.on("huddle-c")
	if len(got) != 1 || !strings.Contains(got[0], ":1>") || !strings.HasSuffix(got[0], "from_standard connected") {
		t.Errorf("the new system = %v, want the codec powered from the PDU's outlet 1", got)
	}
}

func TestADeclaredConnectionIsRefusedInPlainWordsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	decl := func(kv ...any) map[string]any {
		b := map[string]any{"kind": "power-cord", "from_slot": "pdu", "from_port": "3", "to_slot": "codec"}
		for i := 0; i < len(kv); i += 2 {
			b[kv[i].(string)] = kv[i+1]
		}
		return b
	}
	for what, c := range map[string]struct {
		body map[string]any
		code int
		says string
	}{
		"no outlet":           {decl("from_port", ""), 422, "outlet"},
		"an unknown kind":     {decl("kind", "string"), 422, "no kind"},
		"an unknown slot":     {decl("to_slot", "mixer"), 422, "no slot"},
		"itself":              {decl("to_slot", "pdu"), 422, "itself"},
		"the same pair again": {decl("from_port", "4"), 409, "already"},
		"a second supply":     {decl("from_port", "5", "to_port", "psu-b"), 201, ""},
	} {
		if st, raw := f.c.send(f.owner, http.MethodPost, wiredStandard+"/connections", c.body); st != c.code || !strings.Contains(string(raw), c.says) || strings.Contains(string(raw), "storage:") {
			t.Errorf("%s = %d %s, want a %d naming %q", what, st, raw, c.code, c.says)
		}
	}
	viewer := userWithGrants(t, f.ctx, f.dsn, "standard-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	f.c.do(viewer, http.MethodGet, wiredStandard+"/connections", nil, http.StatusOK)
	f.c.do(viewer, http.MethodPost, wiredStandard+"/connections", decl(), http.StatusForbidden)
}

// A declaration withdrawn and then made again takes the cable it left back up,
// so applying settles it and a later refill still moves it.
func TestADeclarationMadeAgainTakesItsCableBackOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	var list struct {
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, wiredStandard+"/connections", nil, http.StatusOK), &list)
	f.c.do(f.owner, http.MethodDelete, wiredStandard+"/connections/"+list.Connections[0].ID, nil, http.StatusNoContent)
	f.declare("power-cord", "pdu", "1", "codec")

	f.c.do(f.owner, http.MethodPost, "/systems/huddle-a:applyConnections", nil, http.StatusOK)
	wantList(t, "the system once applied", f.on("huddle-a"), "pdu-1:1>codec-1 from_standard connected")
	wantList(t, "cables once applied", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")

	f.add("codec-2")
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", "codec", "codec-1"), nil, http.StatusNoContent)
	f.fill(f.owner, "huddle-a", "codec", "codec-2")
	wantList(t, "cables after a refill", f.cables(), "pdu-1:1>codec-2 standard@huddle-a")
}

// lineIDs are the standard's declared connections, in the order declared.
func (f *wiringE2E) lineIDs() []string {
	f.t.Helper()
	var list struct {
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	mustJSON(f.t, f.c.do(f.owner, http.MethodGet, wiredStandard+"/connections", nil, http.StatusOK), &list)
	var out []string
	for _, c := range list.Connections {
		out = append(out, c.ID)
	}
	return out
}

func (f *wiringE2E) removeLine(id string) {
	f.t.Helper()
	f.c.do(f.owner, http.MethodDelete, wiredStandard+"/connections/"+id, nil, http.StatusNoContent)
}

func (f *wiringE2E) apply(system string) {
	f.t.Helper()
	f.c.do(f.owner, http.MethodPost, "/systems/"+system+":applyConnections", nil, http.StatusOK)
}

// A line removed from a standard changes no built system. Each shows the removal
// to apply, and applying it ends the connection, audited.
func TestRemovingALineIsOfferedAndAppliedOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	f.removeLine(f.lineIDs()[0])
	wantList(t, "cables after the removal", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	wantList(t, "the system after the removal", f.on("huddle-a"), "pdu-1:1>codec-1 from_standard to_apply remove")

	bystander := userWithGrants(t, f.ctx, f.dsn, "system-only", []grant{{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "component-editor", scopeKind: "component", scopeID: f.ids["display-1"]}})
	if st, raw := f.c.send(bystander, http.MethodPost, "/systems/huddle-a:applyConnections", nil); st != http.StatusForbidden || !strings.Contains(string(raw), "codec-1") {
		t.Errorf("apply without rights = %d %s, want a 403 naming codec-1", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")

	// Update on one end is enough to let go of it, with no command:issue.
	holder := userWithGrants(t, f.ctx, f.dsn, "one-end", []grant{{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "component-editor", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(holder, http.MethodPost, "/systems/huddle-a:applyConnections", nil, http.StatusOK)
	wantList(t, "cables once applied", f.cables())
	wantList(t, "the system once applied", f.on("huddle-a"))
	if n := f.count(`select count(*) from audit_log where verb = 'end' and resource = 'relationship' and actor_username = 'one-end'`); n != 1 {
		t.Errorf("ends audited under who applied = %d, want 1", n)
	}
}

// Applying a removal gives up one claim: a connection another system or a person
// also claims stays.
func TestApplyingARemovalKeepsASharedOrHandMadeConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "2", "display-1"), http.StatusCreated)
	f.system("huddle-b")
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	f.fill(f.owner, "huddle-a", "display", "display-1")
	f.fill(f.owner, "huddle-b", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-b", "codec", "codec-1")
	for _, id := range f.lineIDs() {
		f.removeLine(id)
	}
	f.apply("huddle-a")
	wantList(t, "cables once one system applies", f.cables(),
		"pdu-1:1>codec-1 standard@huddle-b", "pdu-1:2>display-1 hand")
	f.apply("huddle-b")
	wantList(t, "cables once both apply", f.cables(), "pdu-1:2>display-1 hand")
}

// A system moved to another standard is offered the removal of what its old one
// declared.
func TestChangingASystemsStandardOffersRemovalsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	f.c.do(f.owner, http.MethodPatch, "/systems/huddle-a", map[string]any{"standard_id": ""}, http.StatusOK)
	wantList(t, "the system with no standard", f.on("huddle-a"), "pdu-1:1>codec-1 from_standard to_apply remove")
	f.apply("huddle-a")
	wantList(t, "cables once applied", f.cables())
}

// Connections belong to their components: deleting a system drops its claims and
// leaves every connection, which can still be ended by hand.
func TestDeletingASystemKeepsItsConnectionsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "2", "display-1"), http.StatusCreated)
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	f.fill(f.owner, "huddle-a", "display", "display-1")
	f.c.do(f.owner, http.MethodDelete, "/systems/huddle-a", nil, http.StatusNoContent)
	wantList(t, "cables once the system is deleted", f.cables(), "pdu-1:1>codec-1 ", "pdu-1:2>display-1 hand")

	// Another system takes the unclaimed cable up and then lets go of it, by a
	// removal and by a refill. It was there before, so it stays.
	f.system("huddle-b")
	f.fill(f.owner, "huddle-b", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-b", "codec", "codec-1")
	f.add("codec-2")
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-b", "codec", "codec-1"), nil, http.StatusNoContent)
	f.fill(f.owner, "huddle-b", "codec", "codec-2")
	wantList(t, "cables after a refill", f.cables(),
		"pdu-1:1>codec-1 hand", "pdu-1:1>codec-2 standard@huddle-b", "pdu-1:2>display-1 hand")

	var id string
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	if err := conn.QueryRow(f.ctx, `select c.id::text from connection_relationship c join component t on t.id = c.to_component_id where t.name = 'codec-1' and c.ended_at is null`).Scan(&id); err != nil {
		t.Fatalf("find the cable: %v", err)
	}
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+id, nil, http.StatusNoContent)
	wantList(t, "cables once ended by hand", f.cables(), "pdu-1:1>codec-2 standard@huddle-b", "pdu-1:2>display-1 hand")
}
