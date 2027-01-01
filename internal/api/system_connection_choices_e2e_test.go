package api_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
)

// What one system decides about a connection its standard declares (#3809):
// another port, or not wired there, and going back.

// choice is the address of one system's choice for a declared line.
func choice(system, line string) string {
	return "/systems/" + system + "/connection-choices/" + line
}

// filled is the standard's system with all three slots filled, and the two
// lines: the codec's cord, then the display's.
func (f *wiringE2E) filled() (codec, display string) {
	f.t.Helper()
	f.fill(f.owner, "huddle-a", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-a", "codec", "codec-1")
	f.fill(f.owner, "huddle-a", "display", "display-1")
	ids := f.lineIDs()
	return ids[0], ids[1]
}

func (f *wiringE2E) choose(tok, system, line string, body map[string]any) {
	f.t.Helper()
	f.c.do(tok, http.MethodPatch, choice(system, line), body, http.StatusOK)
}

func (f *wiringE2E) goBack(tok, system, line string) {
	f.t.Helper()
	f.c.do(tok, http.MethodDelete, choice(system, line), nil, http.StatusOK)
}

var notWired = map[string]any{"not_wired": true}

func fromPort(p string) map[string]any { return map[string]any{"from_port": p} }

func TestASystemChangesAPortAndGoesBackOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.choose(f.owner, "huddle-a", display, fromPort("5"))
	wantList(t, "cables with outlet 5", f.cables(), "pdu-1:1>codec-1 standard@huddle-a", "pdu-1:5>display-1 standard@huddle-a")
	wantList(t, "the system with outlet 5", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:5>display-1 changed_here connected wants 2")
	if n := f.count(`select count(*) from audit_log where resource = 'system_connection_choice' and verb = 'create'`); n != 1 {
		t.Errorf("choices audited = %d, want 1", n)
	}
	// The move is an end and a create, each under who chose.
	if n := f.count(`select count(*) from audit_log where resource = 'relationship' and verb = 'end'`); n != 1 {
		t.Errorf("ends audited = %d, want 1", n)
	}
	f.goBack(f.owner, "huddle-a", display)
	wantList(t, "cables gone back", f.cables(), "pdu-1:1>codec-1 standard@huddle-a", "pdu-1:2>display-1 standard@huddle-a")
	wantList(t, "the system gone back", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:2>display-1 from_standard connected")
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left = %d", n)
	}
	// Naming the standard's own port is no choice at all.
	f.choose(f.owner, "huddle-a", display, fromPort("2"))
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices for the standard's own port = %d", n)
	}
	f.c.do(f.owner, http.MethodPatch, choice("huddle-a", display), map[string]any{}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPatch, choice("huddle-a", display), map[string]any{"not_wired": true, "from_port": "3"}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPatch, choice("huddle-a", "0198f1a0-0000-7000-8000-000000000000"), notWired, http.StatusNotFound)
	f.c.do(f.owner, http.MethodPatch, choice("huddle-a", "nonsense"), notWired, http.StatusNotFound)
	f.c.do(f.owner, http.MethodDelete, choice("huddle-a", "nonsense"), nil, http.StatusNotFound)
}

func TestASystemSaysAConnectionIsNotWiredHereOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.choose(f.owner, "huddle-a", display, notWired)
	wantList(t, "cables", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	wantList(t, "the system", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:2>display-1 not_wired_here not_wired")
	f.apply("huddle-a")
	wantList(t, "cables after apply", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	f.goBack(f.owner, "huddle-a", display)
	wantList(t, "cables gone back", f.cables(), "pdu-1:1>codec-1 standard@huddle-a", "pdu-1:2>display-1 standard@huddle-a")
}

// Each kind of choice holds when the same slot is filled again.
func TestARefillKeepsTheSystemsChoiceOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	codec, display := f.filled()
	f.choose(f.owner, "huddle-a", codec, notWired)
	f.choose(f.owner, "huddle-a", display, fromPort("5"))
	for _, s := range [][2]string{{"codec", "codec-2"}, {"display", "display-2"}} {
		f.add(s[1])
		f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", s[0], strings.TrimSuffix(s[1], "2")+"1"), nil, http.StatusNoContent)
		f.fill(f.owner, "huddle-a", s[0], s[1])
	}
	wantList(t, "cables after the refills", f.cables(), "pdu-1:5>display-2 standard@huddle-a")
	wantList(t, "the system after the refills", f.on("huddle-a"),
		"pdu-1:1>codec-2 not_wired_here not_wired", "pdu-1:5>display-2 changed_here connected wants 2")
}

// Two systems share the PDU and the codec. What one decides leaves the other's
// claim, and so the connection, where it was.
func TestAChoiceMovesOnlyThatSystemsClaimOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	codec, _ := f.filled()
	f.system("huddle-b")
	f.fill(f.owner, "huddle-b", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-b", "codec", "codec-1")
	f.choose(f.owner, "huddle-a", codec, notWired)
	wantList(t, "cables", f.cables(), "pdu-1:1>codec-1 standard@huddle-b", "pdu-1:2>display-1 standard@huddle-a")
	wantList(t, "the other system", f.on("huddle-b"), "pdu-1:1>codec-1 from_standard connected")
	f.goBack(f.owner, "huddle-a", codec)
	wantList(t, "cables gone back", f.cables(),
		"pdu-1:1>codec-1 standard@huddle-a,standard@huddle-b", "pdu-1:2>display-1 standard@huddle-a")

	// The codec's one cord is huddle-b's too, so huddle-a cannot move it to
	// another outlet: nothing changes.
	st, raw := f.c.send(f.owner, http.MethodPatch, choice("huddle-a", codec), fromPort("7"))
	if st != http.StatusConflict || !strings.Contains(string(raw), "pdu-1") {
		t.Errorf("moving a shared connection = %d %s, want a 409 naming pdu-1", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(),
		"pdu-1:1>codec-1 standard@huddle-a,standard@huddle-b", "pdu-1:2>display-1 standard@huddle-a")
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices after the refusal = %d", n)
	}
}

// Who may decide: system:update, then what the cables it moves take.
func TestWhoMayChangeASystemsConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	editSystem := grant{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]}
	at := func(role, comp string) grant { return grant{role: role, scopeKind: "component", scopeID: f.ids[comp]} }
	edit := func(c string) grant { return at("component-editor", c) }
	cmd := func(c string) grant { return at("component-commander", c) }
	user := func(name string, grants ...grant) string {
		return userWithGrants(t, f.ctx, f.dsn, strings.ReplaceAll(name, " ", "-"), grants)
	}
	held := []string{"pdu-1:1>codec-1 standard@huddle-a", "pdu-1:2>display-1 standard@huddle-a"}
	for name, c := range map[string]struct {
		grants []grant
		body   map[string]any
		status int
		says   string
	}{
		"port, no update on the display":  {[]grant{editSystem, at("viewer", "display-1"), cmd("display-1"), edit("pdu-1"), cmd("pdu-1")}, fromPort("5"), 403, "component:update on display-1"},
		"port, no command on the display": {[]grant{editSystem, edit("display-1"), edit("pdu-1"), cmd("pdu-1")}, fromPort("5"), 403, "command:issue on display-1"},
		"port, no update on the PDU":      {[]grant{editSystem, edit("display-1"), cmd("display-1"), cmd("pdu-1"), at("viewer", "pdu-1")}, fromPort("5"), 403, "component:update on pdu-1"},
		"port, no command on the PDU":     {[]grant{editSystem, edit("display-1"), cmd("display-1"), edit("pdu-1")}, fromPort("5"), 403, "command:issue on pdu-1"},
		"port, nothing on the PDU":        {[]grant{editSystem, edit("display-1"), cmd("display-1")}, fromPort("5"), 403, "command:issue on pdu-1, component:update on pdu-1"},
		"not wired, update on neither":    {[]grant{editSystem, at("viewer", "display-1"), at("viewer", "pdu-1")}, notWired, 403, "component:update on display-1"},
		"system read only":                {[]grant{{role: "system-reader", scopeKind: "system", scopeID: f.ids["huddle-a"]}, edit("display-1"), cmd("display-1"), edit("pdu-1"), cmd("pdu-1")}, notWired, 403, ""},
		"read only":                       {[]grant{{role: "viewer", scopeKind: "all"}}, notWired, 403, ""},
	} {
		tok := user(name, c.grants...)
		st, raw := f.c.send(tok, http.MethodPatch, choice("huddle-a", display), c.body)
		if st != c.status || !strings.Contains(string(raw), c.says) || strings.Contains(string(raw), f.ids["pdu-1"]) {
			t.Errorf("%s = %d %s, want %d saying %q", name, st, raw, c.status, c.says)
		}
		wantList(t, name+": cables", f.cables(), held...)
		if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
			t.Fatalf("%s left a choice behind", name)
		}
	}
	// Letting go takes update on one end, and no command right.
	one := user("one end", editSystem, edit("display-1"))
	f.choose(one, "huddle-a", display, notWired)
	wantList(t, "cables once let go", f.cables(), held[0])
	// Going back makes the connection again, which takes both rights on both.
	st, raw := f.c.send(one, http.MethodDelete, choice("huddle-a", display), nil)
	if st != http.StatusForbidden || !strings.Contains(string(raw), "command:issue on pdu-1") {
		t.Errorf("go back without rights = %d %s, want a 403 naming pdu-1", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(), held[0])
	both := user("holds both", editSystem, edit("display-1"), cmd("display-1"), edit("pdu-1"), cmd("pdu-1"))
	f.goBack(both, "huddle-a", display)
	wantList(t, "cables gone back", f.cables(), held...)
}

func TestARoleAtALocationHoldingOneEndCannotChangeAPortOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	for _, l := range []string{"here", "there"} {
		f.count(`with l as (insert into location (name, location_type) select '` + l + `', id from location_type order by name limit 1 returning 1) select count(*) from l`)
	}
	f.count(`with u as (update component set location_id = (select id from location where name = case when component.name = 'pdu-1' then 'there' else 'here' end) returning 1) select count(*) from u`)
	_, display := f.filled()
	here := entityID(t, f.c, f.owner, "/locations", "here")
	tok := userWithGrants(t, f.ctx, f.dsn, "here-only", []grant{
		{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]},
		{role: "component-editor", scopeKind: "location", scopeID: here},
		{role: "component-commander", scopeKind: "location", scopeID: here},
	})
	st, raw := f.c.send(tok, http.MethodPatch, choice("huddle-a", display), fromPort("5"))
	if st != http.StatusForbidden || !strings.Contains(string(raw), "command:issue on pdu-1, component:update on pdu-1") {
		t.Fatalf("change a port = %d %s, want a 403 naming the PDU", st, raw)
	}
	// One end is enough to let go.
	f.choose(tok, "huddle-a", display, notWired)
}

// The standard moves on after a system has decided.
func TestAStandardChangedAfterAChoiceOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	codec, display := f.filled()
	f.choose(f.owner, "huddle-a", display, fromPort("5"))
	f.choose(f.owner, "huddle-a", codec, notWired)
	for _, id := range []string{codec, display} {
		f.c.do(f.owner, http.MethodPatch, wiredStandard+"/connections/"+id, map[string]any{"from_port": "8" + id[len(id)-1:], "to_port": ""}, http.StatusOK)
	}
	f.c.do(f.owner, http.MethodPatch, wiredStandard+"/connections/"+display, map[string]any{"from_port": "9"}, http.StatusOK)
	wantList(t, "the system, lines changed", f.on("huddle-a"),
		"pdu-1:5>display-1 changed_here connected wants 9", "pdu-1:8"+codec[len(codec)-1:]+">codec-1 not_wired_here not_wired")
	f.apply("huddle-a")
	wantList(t, "cables after apply", f.cables(), "pdu-1:5>display-1 standard@huddle-a")

	// A port only the standard decides still changes on apply.
	f.c.do(f.owner, http.MethodPatch, wiredStandard+"/connections/"+display, map[string]any{"to_port": "psu1"}, http.StatusOK)
	wantList(t, "the system, a new input", f.on("huddle-a")[:1], "pdu-1:5>display-1 changed_here to_apply change wants 9")
	f.apply("huddle-a")
	wantList(t, "cables with the new input", f.cables(), "pdu-1:5>display-1 standard@huddle-a")
	if n := f.count(`select count(*) from connection_relationship where ended_at is null and to_port = 'psu1'`); n != 1 {
		t.Errorf("cables into psu1 = %d, want 1", n)
	}

	// A removed line leaves no choice to keep: what the system holds is offered
	// for removal, and a line it said was not wired is gone.
	f.removeLine(codec)
	f.removeLine(display)
	wantList(t, "the system, lines removed", f.on("huddle-a"), "pdu-1:5>display-1 from_standard to_apply remove")
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left for removed lines = %d", n)
	}
}

// A choice is for a line of one standard: a system moved to another has none of
// it, and finds it again when it moves back.
func TestASystemMovedToAnotherStandardOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	codec, display := f.filled()
	f.choose(f.owner, "huddle-a", display, fromPort("5"))
	f.choose(f.owner, "huddle-a", codec, notWired)
	f.c.do(f.owner, http.MethodPatch, "/systems/huddle-a", map[string]any{"standard_id": ""}, http.StatusOK)
	wantList(t, "the system with no standard", f.on("huddle-a"), "pdu-1:5>display-1 from_standard to_apply remove")
	f.c.do(f.owner, http.MethodPatch, choice("huddle-a", display), notWired, http.StatusNotFound)
	f.apply("huddle-a")
	wantList(t, "cables once applied", f.cables())
	f.c.do(f.owner, http.MethodDelete, "/systems/huddle-a", nil, http.StatusNoContent)
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left by a deleted system = %d", n)
	}
}

// Two people change one line at once: each write takes its turn, and the line
// ends with one cable and one claim.
func TestTwoChoicesAtTheSameMomentOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	for i := range 6 {
		bodies := []map[string]any{fromPort("5"), {"to_port": "psu1"}}
		if i%2 == 1 {
			bodies = []map[string]any{fromPort("6"), notWired}
		}
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for j, b := range bodies {
			wg.Go(func() { codes[j], _ = f.c.send(f.owner, http.MethodPatch, choice("huddle-a", display), b) })
		}
		wg.Wait()
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
			t.Fatalf("round %d: codes = %v", i, codes)
		}
		claims := f.count(`select count(*) from connection_claim where standard_connection_id = $1`, display)
		wired := f.count(`select count(*) from system_connection_choice where standard_connection_id = $1 and not not_wired`, display)
		unwired := f.count(`select count(*) from system_connection_choice where standard_connection_id = $1 and not_wired`, display)
		if unwired == 1 && claims != 0 || unwired == 0 && claims != 1 || wired+unwired != 1 {
			t.Errorf("round %d: claims = %d, port choices = %d, not wired = %d", i, claims, wired, unwired)
		}
		if i%2 == 0 {
			// Both ports were given, so neither write lost the other's.
			if n := f.count(`select count(*) from system_connection_choice where from_port = '5' and to_port = 'psu1'`); n != 1 {
				t.Errorf("round %d: a port was lost", i)
			}
		}
		f.goBack(f.owner, "huddle-a", display)
	}
}

// A choice made while a position is empty still lets go of what the system
// held for the line, and holds once the position is filled.
func TestNotWiredWhileThePositionIsEmptyOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", "display", "display-1"), nil, http.StatusNoContent)
	f.choose(f.owner, "huddle-a", display, notWired)
	wantList(t, "cables", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
	f.add("display-2")
	f.fill(f.owner, "huddle-a", "display", "display-2")
	wantList(t, "cables once filled again", f.cables(), "pdu-1:1>codec-1 standard@huddle-a")
}

// A cable someone added by hand is not the system's to move. A change that
// would need it gone is refused whole; going back leaves it and says so.
func TestAChoiceBesideAHandMadeConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.choose(f.owner, "huddle-a", display, notWired)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "7", "display-1"), http.StatusCreated)
	held := []string{"pdu-1:1>codec-1 standard@huddle-a", "pdu-1:7>display-1 hand"}

	st, raw := f.c.send(f.owner, http.MethodPatch, choice("huddle-a", display), fromPort("5"))
	if st != http.StatusConflict || !strings.Contains(string(raw), "display-1 is already connected from pdu-1") {
		t.Errorf("a port beside a hand cable = %d %s, want a 409 naming both", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(), held...)

	f.goBack(f.owner, "huddle-a", display)
	wantList(t, "cables gone back", f.cables(), held...)
	wantList(t, "the system gone back", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:7>display-1 changed_here connected wants 2")
	// The port the hand cable is on is what this system has: choosing it takes the cable up.
	f.choose(f.owner, "huddle-a", display, fromPort("7"))
	wantList(t, "cables taken up", f.cables(), "pdu-1:1>codec-1 standard@huddle-a", "pdu-1:7>display-1 hand,standard@huddle-a")
	f.choose(f.owner, "huddle-a", display, notWired)
	wantList(t, "the hand cable stays", f.cables(), held...)
}

// An install that already has standard connections takes the upgrade with every
// connection and claim, and its systems can then choose.
func TestAnInstallWithStandardConnectionsTakesChoicesOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	before := f.cables()
	if err := migrate.RollbackBelow(f.dsn, "20261231222008"); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	wantList(t, "cables after the upgrade", f.cables(), before...)
	wantList(t, "the system after the upgrade", f.on("huddle-a"),
		"pdu-1:1>codec-1 from_standard connected", "pdu-1:2>display-1 from_standard connected")
	f.choose(f.owner, "huddle-a", display, fromPort("5"))
}

// A port one system chooses is never written onto a connection another system
// also relies on, even one that names no port there yet.
func TestAChoiceWritesNoPortOntoASharedConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	line := f.declare("hdmi-cable", "codec", "", "display")
	f.filled()
	f.system("huddle-b")
	f.fill(f.owner, "huddle-b", "codec", "codec-1")
	f.fill(f.owner, "huddle-b", "display", "display-1")
	before := f.cables()
	ports := `select count(*) from connection_relationship where kind = 'hdmi-cable' and (from_port is not null or to_port is not null)`
	st, raw := f.c.send(f.owner, http.MethodPatch, choice("huddle-a", line), map[string]any{"to_port": "hdmi2"})
	if st != http.StatusConflict {
		t.Errorf("a port on a shared connection = %d %s, want a 409", st, raw)
	}
	wantList(t, "cables after the refusal", f.cables(), before...)
	if n := f.count(ports); n != 0 {
		t.Errorf("ports written onto the shared cable = %d", n)
	}
}

// Going back with nothing held is not refused because what is there now would
// make the standard's connection a loop.
func TestGoingBackBesideALoopOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.choose(f.owner, "huddle-a", display, notWired)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "display-1", "1", "pdu-1"), http.StatusCreated)
	f.goBack(f.owner, "huddle-a", display)
	wantList(t, "cables", f.cables(), "display-1:1>pdu-1 hand", "pdu-1:1>codec-1 standard@huddle-a")
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left = %d", n)
	}
}

// A cable others rely on, which would take a port this system chose, is not
// taken up when the slot is filled, and the list says blocked rather than a
// change that applying would never make.
func TestTheListSaysBlockedWhereApplyWouldNotTakeACableUpOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.system("huddle-b")
	f.fill(f.owner, "huddle-b", "pdu", "pdu-1")
	f.fill(f.owner, "huddle-b", "display", "display-1")
	f.c.do(f.owner, http.MethodDelete, assignPath("huddle-a", "display", "display-1"), nil, http.StatusNoContent)
	f.choose(f.owner, "huddle-a", display, map[string]any{"to_port": "psu1"})
	f.fill(f.owner, "huddle-a", "display", "display-1")
	shared := f.cables()
	want := []string{"pdu-1:1>codec-1 from_standard connected",
		"pdu-1:2>display-1 added_here connected", "pdu-1:2>display-1 changed_here blocked wants 2 blocked by pdu-1"}
	wantList(t, "the system once filled", f.on("huddle-a"), want...)
	f.apply("huddle-a")
	wantList(t, "cables after apply", f.cables(), shared...)
	wantList(t, "the system after apply", f.on("huddle-a"), want...)
}
