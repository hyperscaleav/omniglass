package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Making, reading and ending power, connection, host and signal relationships
// (#3634) through the same code as the other types, each held to its row of
// the relationship type catalog.

// join is a relationship of a type from one component to another.
func join(ty, upstream, instance, downstream string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: ty, Upstream: upstream, UpstreamInstance: instance, DownstreamKind: "component", Downstream: downstream}
}

func (f relFixture) make(t *testing.T, spec storage.RelationshipSpec) *storage.Relationship {
	t.Helper()
	r, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, allRelScopes())
	if err != nil {
		t.Fatalf("make %+v: %v", spec, err)
	}
	return r
}

// refusedWith is what a create was refused with: its sentence, and whether it
// conflicts with what is already there.
func refusedWith(err error) (string, bool) {
	var r *storage.RelationshipRefusal
	if errors.As(err, &r) {
		return r.Reason, r.Conflict
	}
	return fmt.Sprintf("not a refusal: %v", err), false
}

// relAudits is every audit row of one resource id, as resource:verb.
func (f relFixture) relAudits(t *testing.T, id string) []string {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `select resource || ':' || verb from audit_log where resource_id = $1 order by seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// Each of the four is made with every part its type has, reads back the same
// from the create, the component's list and the fleet's, leaves an audit row
// and history, and ends and is purged as the others are.
func TestPowerConnectionHostAndSignalAreMadeReadAndEnded(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	power := join("power", "up-1", "3", "down-1")
	power.DownstreamInstance, power.QuorumGroup = "psu-1", "supplies"
	signal := join("signal", "up-1", "out-2", "down-1")
	signal.DownstreamInstance, signal.Carries = "hdmi-1", "media"
	for _, spec := range []storage.RelationshipSpec{power, join("connection", "up-1", "", "down-1"), join("connection", "up-1", "ge3", "down-1"), join("host", "up-1", "4", "down-1"), signal} {
		made := f.make(t, spec)
		if made.Type != spec.Type || made.UpstreamName != "up-1" || made.UpstreamInstance != spec.UpstreamInstance || made.DownstreamName != "down-1" ||
			textOr(made.DownstreamInstance) != spec.DownstreamInstance || made.Carries != spec.Carries || made.QuorumGroup != spec.QuorumGroup || made.By != "hand" || made.EndedAt != nil {
			t.Errorf("made %+v\n from %+v", made, spec)
		}
		for _, comp := range []string{"up-1", "down-1"} {
			l, err := f.gw.ListComponentRelationships(f.ctx, comp, spec.Type, allRelScopes())
			if err != nil || !slices.ContainsFunc(l.Relationships, func(r storage.Relationship) bool {
				return r.ID == made.ID && r.Carries == spec.Carries && r.QuorumGroup == spec.QuorumGroup && textOr(r.DownstreamInstance) == spec.DownstreamInstance
			}) {
				t.Errorf("%s's %s list = %+v, %v; want the one made", comp, spec.Type, l, err)
			}
		}
		if err := f.gw.PurgeRelationship(f.ctx, f.actor, made.ID, allRelScopes()); !errors.Is(err, storage.ErrRelationshipNotEnded) {
			t.Errorf("purge a live %s = %v", spec.Type, err)
		}
		if err := f.gw.EndRelationship(f.ctx, f.actor, made.ID, allRelScopes()); err != nil {
			t.Errorf("end the %s: %v", spec.Type, err)
		}
		if h := f.relHistory(t, made.ID); !slices.Equal(h, []string{spec.Type + ":created:up-1:down-1", spec.Type + ":ended:up-1:down-1"}) {
			t.Errorf("the %s's history = %v", spec.Type, h)
		}
		if err := f.gw.PurgeRelationship(f.ctx, f.actor, made.ID, allRelScopes()); err != nil {
			t.Errorf("purge the %s: %v", spec.Type, err)
		}
		if n := f.count(t, `select count(*) from relationship_history where relationship_id = $1`, made.ID); n != 0 {
			t.Errorf("the purged %s keeps %d history rows", spec.Type, n)
		}
		if a := f.relAudits(t, made.ID); !slices.Equal(a, []string{"relationship:create", "relationship:delete", "relationship:purge"}) {
			t.Errorf("the %s's audit rows = %v", spec.Type, a)
		}
	}
	if l, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, allRelScopes()); err != nil || len(l.Relationships) != 0 {
		t.Errorf("the fleet list once all have ended = %+v, %v", l, err)
	}
}

func textOr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Each refusal is one sentence that says what to change, and what conflicts
// with a live relationship is told apart from what was never allowed.
func TestARelationshipOutsideItsTypesRulesIsRefused(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1", "down-2")
	f.make(t, join("power", "up-1", "1", "down-1"))
	f.make(t, join("connection", "up-1", "", "down-1"))
	f.make(t, join("host", "up-1", "3", "down-1"))
	sig := join("signal", "up-1", "", "down-1")
	sig.Carries = "media"
	f.make(t, sig)

	with := func(s storage.RelationshipSpec, set func(*storage.RelationshipSpec)) storage.RelationshipSpec {
		set(&s)
		return s
	}
	for name, c := range map[string]struct {
		spec     storage.RelationshipSpec
		conflict bool
		says     string
	}{
		"power on nothing":            {join("power", "up-2", "", "down-1"), false, "an outlet, a port or an output"},
		"power from itself":           {join("power", "up-1", "1", "up-1"), false, "two different components"},
		"a key on power":              {with(join("power", "up-2", "1", "down-1"), func(s *storage.RelationshipSpec) { s.Key, s.Value = "ucc-room-id", "1" }), false, "takes no key or value"},
		"a supply on a connection":    {with(join("connection", "up-2", "", "down-1"), func(s *storage.RelationshipSpec) { s.DownstreamInstance = "psu-1" }), false, "leave downstream_instance out"},
		"a quorum on a host":          {with(join("host", "up-2", "", "down-2"), func(s *storage.RelationshipSpec) { s.QuorumGroup = "a" }), false, "leave quorum_group out"},
		"a quorum on a record":        {with(observe("R-1", "room-a"), func(s *storage.RelationshipSpec) { s.QuorumGroup = "a" }), false, "leave quorum_group out"},
		"a long quorum group":         {with(join("power", "up-2", "1", "down-1"), func(s *storage.RelationshipSpec) { s.QuorumGroup = strings.Repeat("q", 65) }), false, "1 to 64 characters"},
		"a long instance":             {join("power", "up-2", strings.Repeat("9", 257), "down-1"), false, "1 to 256 characters"},
		"a long supply":               {with(join("power", "up-2", "1", "down-1"), func(s *storage.RelationshipSpec) { s.DownstreamInstance = strings.Repeat("9", 257) }), false, "1 to 256 characters"},
		"a signal that says nothing":  {join("signal", "up-2", "", "down-1"), false, "media, audio or control"},
		"a signal carrying smoke":     {with(join("signal", "up-2", "", "down-1"), func(s *storage.RelationshipSpec) { s.Carries = "smoke" }), false, "media, audio or control"},
		"power that carries audio":    {with(join("power", "up-2", "1", "down-1"), func(s *storage.RelationshipSpec) { s.Carries = "audio" }), false, "leave carries out"},
		"the same power again":        {join("power", "up-1", "1", "down-1"), true, "already have a live power relationship on the same outlet"},
		"the same connection again":   {join("connection", "up-1", "", "down-1"), true, "already have a live connection relationship"},
		"the same signal, other load": {with(sig, func(s *storage.RelationshipSpec) { s.Carries = "audio" }), true, "already have a live signal relationship"},
		"a second host":               {join("host", "up-2", "", "down-1"), true, "already has a live host relationship"},
		"a second card in one slot":   {join("host", "up-1", "3", "down-2"), true, "this card slot already has a live host relationship"},
	} {
		_, err := f.gw.CreateRelationship(f.ctx, f.actor, c.spec, allRelScopes())
		if why, conflict := refusedWith(err); conflict != c.conflict || !strings.Contains(why, c.says) {
			t.Errorf("%s: refused (conflict %v) %q, want conflict %v saying %q", name, conflict, why, c.conflict, c.says)
		}
	}
	toSystem := join("power", "up-1", "1", "room-a")
	toSystem.DownstreamKind = "system"
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, toSystem, allRelScopes()); !errors.Is(err, storage.ErrRelationshipEndKind) {
		t.Errorf("power to a system = %v, want ErrRelationshipEndKind", err)
	}
	// What the rules do allow: more than one of each where the type has no
	// limit, and a place freed by ending what held it.
	f.make(t, join("power", "up-1", "2", "down-1"))
	f.make(t, join("power", "up-1", "1", "down-2"))
	f.make(t, join("connection", "up-1", "ge1", "down-1"))
	f.make(t, join("connection", "up-1", "ge1", "down-2"))
	f.make(t, join("host", "up-2", "", "down-2"))
	if n := f.count(t, `select count(*) from audit_log where resource = 'relationship'`); n != 9 {
		t.Errorf("%d audit rows, want one for each of the 9 made and none for a refusal", n)
	}
}

// A loop of one type is refused, however long; a loop that needs two types is
// allowed, as it is between dependencies of two kinds.
func TestARelationshipThatClosesALoopOfItsTypeIsRefused(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "a", "b", "c")
	for _, ty := range []string{"power", "connection", "host", "signal"} {
		spec := func(up, down string) storage.RelationshipSpec {
			s := join(ty, up, "", down)
			if ty == "power" {
				s.UpstreamInstance = "1"
			}
			if ty == "signal" {
				s.Carries = "control"
			}
			return s
		}
		f.make(t, spec("a", "b"))
		bc := f.make(t, spec("b", "c"))
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec("c", "a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipCycle) {
			t.Errorf("a %s loop of three = %v, want ErrRelationshipCycle", ty, err)
		}
		// An ended relationship is in no loop.
		if err := f.gw.EndRelationship(f.ctx, f.actor, bc.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
		last := f.make(t, spec("c", "a"))
		if err := f.gw.EndRelationship(f.ctx, f.actor, last.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	// a powers b, and b connects a.
	f.make(t, join("connection", "c", "", "a"))
	f.make(t, join("power", "a", "9", "c"))
}

// Making or ending one takes update on the downstream, and on the upstream
// what the type's catalog row says: update for power and connection, read for
// host and signal. An end outside read is not found.
func TestTheUpstreamPermissionIsTheTypesOwn(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	all := scope.Set{All: true}
	down := scope.Set{IDs: []string{f.rooms["down-1"]}}
	for ty, needsUpdate := range map[string]bool{"power": true, "connection": true, "host": false, "signal": false} {
		spec := join(ty, "up-1", "1", "down-1")
		if ty == "signal" {
			spec.Carries = "audio"
		}
		readsUp := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: down}
		made, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, readsUp)
		var end *storage.RelationshipEndError
		if needsUpdate {
			if !errors.As(err, &end) || end.End != "upstream" || !errors.Is(err, storage.ErrComponentForbidden) {
				t.Errorf("%s with read on the upstream = %v, want the upstream forbidden", ty, err)
			}
			made = f.make(t, spec)
		} else if err != nil {
			t.Errorf("%s with read on the upstream = %v, want it made", ty, err)
			continue
		}
		hidden := storage.RelationshipScopes{ComponentRead: down, ComponentUpdate: down}
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, hidden); !errors.As(err, &end) || end.End != "upstream" || !errors.Is(err, storage.ErrComponentNotFound) {
			t.Errorf("%s from a component outside read = %v, want the upstream not found", ty, err)
		}
		if l, err := f.gw.ListComponentRelationships(f.ctx, "down-1", ty, hidden); err != nil || len(l.Relationships) != 0 || l.Hidden != 1 {
			t.Errorf("%s list with the upstream outside read = %+v, %v; want it counted only", ty, l, err)
		}
		if err := f.gw.EndRelationship(f.ctx, f.actor, made.ID, hidden); !errors.Is(err, storage.ErrRelationshipNotFound) {
			t.Errorf("end %s with the upstream outside read = %v, want not found", ty, err)
		}
		err = f.gw.EndRelationship(f.ctx, f.actor, made.ID, readsUp)
		if needsUpdate != errors.Is(err, storage.ErrComponentForbidden) {
			t.Errorf("end %s with read on the upstream = %v, want forbidden %v", ty, err, needsUpdate)
		}
		readOnly := storage.RelationshipScopes{ComponentRead: all}
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, readOnly); !errors.As(err, &end) || end.End != "downstream" || !errors.Is(err, storage.ErrComponentForbidden) {
			t.Errorf("%s with no update on the downstream = %v, want the downstream forbidden", ty, err)
		}
	}
}

// An instance reads with the word its component's driver counts its rows by,
// and whether the component still reports that row: never reported until it
// has, missing since a complete read left it out, and unknown while the
// component is not heard.
func TestAnInstanceReadsItsRowNounAndPresence(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "mixer-1", "display-1")
	poll := func(name, row string) string {
		return fmt.Sprintf(`{"name":%q,"row":%q,"schedule":{"every":"30s"},"request":{"walk":{"columns":["1.2"]}},"emits":[{"name":"outlet-state","extract":{"oid":"1.2"}}]}`, name, row)
	}
	endpoint := func(comp, drv string, polls ...string) string {
		mustExec(t, f.conn, `insert into driver (name, label, version, spec) values ($1, $1, '1.0.0', $2::jsonb)`, drv, `{"version":1,"transport":"snmp","polls":[`+strings.Join(polls, ",")+`]}`)
		var id string
		if err := f.conn.QueryRow(f.ctx, `insert into endpoint (component, name, transport, driver_id) select $1::uuid, 'snmp', 'snmp', id from driver where name = $2 returning id::text`, f.rooms[comp], drv).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	row := func(ep, fn, instance string, missing *time.Time) {
		mustExec(t, f.conn, `insert into table_read (endpoint_id, function_name, read_at) values ($1, $2, now()) on conflict do nothing`, ep, fn)
		mustExec(t, f.conn, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at, missing_since) values ($1, $2, $3, now(), $4)`, ep, fn, instance, missing)
	}
	// A neighbor is a row too, and no outlet.
	pdu := endpoint("pdu-1", "a-pdu", poll("outlets", "outlet"), poll("neighbors", "neighbor"))
	gone := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	row(pdu, "outlets", "1", nil)
	row(pdu, "outlets", "2", &gone)
	row(pdu, "neighbors", "3", nil)
	// The display's supplies are a table of its own.
	endpoint("display-1", "a-display", poll("supplies", "supply"))

	live, missing, never := join("power", "pdu-1", "1", "display-1"), join("power", "pdu-1", "2", "display-1"), join("power", "pdu-1", "3", "display-1")
	live.DownstreamInstance = "a"
	f.make(t, live)
	f.make(t, missing)
	f.make(t, never)
	f.make(t, join("host", "pdu-1", "", "display-1"))
	// A component with no driver reports nothing, and has no word for a row.
	f.make(t, join("power", "mixer-1", "1", "display-1"))

	read := func() map[string]storage.Relationship {
		l, err := f.gw.ListComponentRelationships(f.ctx, "display-1", "", allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]storage.Relationship{}
		for _, r := range l.Relationships {
			out[r.UpstreamName+"/"+r.UpstreamInstance] = r
		}
		return out
	}
	got := read()
	for at, want := range map[string][3]string{
		"pdu-1/1":   {"outlet", "live", "supply"},
		"pdu-1/2":   {"outlet", "missing", ""},
		"pdu-1/3":   {"outlet", "never_reported", ""},
		"pdu-1/":    {"", "", ""},
		"mixer-1/1": {"", "never_reported", ""},
	} {
		r := got[at]
		if have := [3]string{r.UpstreamRow, r.Presence, r.DownstreamRow}; have != want {
			t.Errorf("%s reads %q, want %q", at, have, want)
		}
	}
	if m := got["pdu-1/2"].MissingSince; m == nil || !m.Equal(gone) {
		t.Errorf("outlet 2 missing since %v, want %v", m, gone)
	}
	mustExec(t, f.conn, unreachableSQL, `pdu-1`)
	got = read()
	if got["pdu-1/1"].Presence != "unknown" || got["pdu-1/2"].Presence != "unknown" || got["pdu-1/3"].Presence != "never_reported" {
		t.Errorf("while the PDU is not heard its outlets read %q, %q and %q, want unknown, unknown and never_reported",
			got["pdu-1/1"].Presence, got["pdu-1/2"].Presence, got["pdu-1/3"].Presence)
	}
}

// A relationship on a port or an outlet says what its upstream last reported
// for that row: the link of a port a component is connected through, and the
// state the upstream's driver reads for a row that powers it (an outlet, a PoE
// port), with whether that word means off. A row it never reported has none.
func TestAnInstanceReadsWhatItsUpstreamLastSaidOfIt(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "switch-1", "display-1", "camera-1")
	driverOf := func(comp, name, provides string) {
		mustExec(t, f.conn, `insert into driver (name, label, version, spec) values ($1, $1, '1.0.0', $2::jsonb)`, name,
			`{"version":1,"transport":"snmp","polls":[],"provides":[`+provides+`]}`)
		mustExec(t, f.conn, `insert into endpoint (component, name, transport, driver_id) select $1::uuid, 'snmp', 'snmp', id from driver where name = $2`, f.rooms[comp], name)
	}
	driverOf("pdu-1", "a-pdu", `{"type":"power","instances":"outlets","values":["outlet-state"],"state":{"key":"outlet-state","off":["off"]}}`)
	driverOf("switch-1", "a-switch", `{"type":"power","instances":"ports","values":["poe-state"],"state":{"key":"poe-state","off":["off","disabled"]}}`)
	said := func(owner, key, instance, value string) {
		t.Helper()
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: owner, Key: key, Instance: instance, Value: value, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	said("pdu-1", "outlet-state", "1", "on")
	said("pdu-1", "outlet-state", "3", "off")
	said("switch-1", "link-state", "ge1", "up")
	said("switch-1", "link-state", "ge2", "down")
	said("switch-1", "poe-state", "ge2", "disabled")
	f.make(t, join("power", "pdu-1", "1", "display-1"))
	f.make(t, join("power", "pdu-1", "3", "display-1"))
	f.make(t, join("power", "pdu-1", "4", "display-1"))
	f.make(t, join("connection", "switch-1", "ge1", "display-1"))
	f.make(t, join("connection", "switch-1", "ge2", "camera-1"))
	f.make(t, join("connection", "switch-1", "ge9", "camera-1"))
	f.make(t, join("power", "switch-1", "ge2", "camera-1"))
	f.make(t, join("host", "pdu-1", "", "camera-1"))

	read := func(comp string, sc storage.RelationshipScopes) map[string]storage.Relationship {
		l, err := f.gw.ListComponentRelationships(f.ctx, comp, "", sc)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]storage.Relationship{}
		for _, r := range l.Relationships {
			out[r.Type+" "+r.UpstreamName+"/"+r.UpstreamInstance] = r
		}
		return out
	}
	type state struct {
		said string
		off  bool
	}
	check := func(comp string, got map[string]storage.Relationship, want map[string]state) {
		t.Helper()
		for at, w := range want {
			r, ok := got[at]
			if !ok {
				t.Errorf("%s: no relationship %q", comp, at)
				continue
			}
			if have := (state{r.UpstreamState, r.UpstreamOff}); have != w {
				t.Errorf("%s: %s reads %+v, want %+v", comp, at, have, w)
			}
		}
	}
	check("display-1", read("display-1", allRelScopes()), map[string]state{
		"power pdu-1/1":           {"on", false},
		"power pdu-1/3":           {"off", true},
		"power pdu-1/4":           {},
		"connection switch-1/ge1": {"up", false},
	})
	check("camera-1", read("camera-1", allRelScopes()), map[string]state{
		"connection switch-1/ge2": {"down", true},
		"connection switch-1/ge9": {},
		"power switch-1/ge2":      {"disabled", true},
		"host pdu-1/":             {},
	})
	// The PDU's own page reads the same facts from its side.
	check("pdu-1", read("pdu-1", allRelScopes()), map[string]state{"power pdu-1/3": {"off", true}})

	// A reader who may not read the PDU is not shown the relationship, so not
	// what the PDU said either: it is counted.
	all := scope.Set{All: true}
	noPDU := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["display-1"], f.rooms["switch-1"]}}, ComponentUpdate: all}
	l, err := f.gw.ListComponentRelationships(f.ctx, "display-1", "power", noPDU)
	if err != nil || len(l.Relationships) != 0 || l.Hidden != 3 {
		t.Errorf("display-1's power list for a reader without the PDU = %+v, %v; want nothing named and 3 counted", l, err)
	}
}
