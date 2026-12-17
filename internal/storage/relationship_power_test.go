package storage_test

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The power, connection, host and signal tables and relationship_proposal
// (#3634), held to what the design says each may contain.

// powerTypesVersion is the first migration of the four types.
const powerTypesVersion = "20261217163500"

// relate inserts one row and gives back the constraint that refused it, or "".
func (f relFixture) relate(t *testing.T, sql string, args ...any) string {
	t.Helper()
	_, err := f.conn.Exec(f.ctx, sql, args...)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &pgErr) && pgErr.ConstraintName != "":
		return pgErr.ConstraintName
	case errors.As(err, &pgErr) && pgErr.ColumnName != "":
		return pgErr.ColumnName + " is null"
	}
	t.Fatalf("%v\n%s", err, sql)
	return ""
}

// Each table takes the relationships its type allows, and refuses the rest by
// name: one live row for a pair of ends and their instances, one host for each
// card and one card in each card slot, and what a signal carries.
func TestTheTablesHoldWhatTheirTypesAllow(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "a", "b", "c", "d")
	id := f.rooms
	id["ucc-cloud"] = f.observedBy
	power := func(up, outlet, down string, supply any) string {
		return f.relate(t, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, downstream_instance, by)
			values ($1, nullif($2, ''), $3, $4, 'hand')`, id[up], outlet, id[down], supply)
	}
	connection := func(up, down string, port any) string {
		return f.relate(t, `insert into connection_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, $2, $3, 'hand')`, id[up], port, id[down])
	}
	host := func(up, down string, slot any) string {
		return f.relate(t, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, $2, $3, 'hand')`, id[up], slot, id[down])
	}
	signal := func(up, down string, in, carries any) string {
		return f.relate(t, `insert into signal_relationship (upstream_component_id, downstream_component_id, downstream_instance, carries, by) values ($1, $2, $3, $4, 'hand')`, id[up], id[down], in, carries)
	}
	for _, c := range []struct{ what, got, want string }{
		{"power on an outlet", power("a", "1", "b", nil), ""},
		{"the same outlet again", power("a", "1", "b", nil), "power_relationship_live_key"},
		{"the same outlet, to a supply", power("a", "1", "b", "psu-1"), ""},
		{"a second outlet to the same component", power("a", "2", "b", nil), ""},
		{"one outlet to two components", power("a", "1", "c", nil), ""},
		{"power on no outlet", power("a", "", "d", nil), "upstream_instance is null"},
		{"power from itself", power("a", "1", "a", nil), "power_relationship_not_itself_check"},
		{"a connection with no port", connection("a", "b", nil), ""},
		{"the same connection again", connection("a", "b", nil), "connection_relationship_live_key"},
		{"the same pair on a port", connection("a", "b", "ge1"), ""},
		{"two components behind one port", connection("a", "c", "ge1"), ""},
		{"a host with no card slot", host("a", "b", nil), ""},
		{"a second host for one component", host("c", "b", nil), "host_relationship_live_downstream_key"},
		{"a second component on that host", host("a", "c", nil), ""},
		{"a card in a card slot", host("a", "d", "3"), ""},
		{"a second card in that card slot", host("a", "ucc-cloud", "3"), "host_relationship_live_card_slot_key"},
		{"a signal", signal("a", "b", nil, "media"), ""},
		{"the same signal again", signal("a", "b", nil, "audio"), "signal_relationship_live_key"},
		{"a signal to one input", signal("a", "b", "hdmi-1", "media"), ""},
		{"a signal that carries nothing", signal("a", "c", nil, nil), "carries is null"},
		{"a signal that carries something else", signal("a", "c", nil, "smoke"), "signal_relationship_carries_check"},
	} {
		if c.got != c.want {
			t.Errorf("%s: refused by %q, want %q", c.what, c.got, c.want)
		}
	}
	// Ending a relationship keeps its row and frees its place.
	mustExec(t, f.conn, `update host_relationship set ended_at = now() where downstream_component_id = $1`, id["b"])
	if got := host("c", "b", nil); got != "" {
		t.Errorf("a new host once the first ended: refused by %q", got)
	}
	// Deleting an end removes the rows, ended ones too, and history keeps the names.
	mustExec(t, f.conn, `delete from component where id = $1`, id["a"])
	for _, ty := range []string{"power", "connection", "host", "signal"} {
		if n := f.count(t, `select count(*) from `+ty+`_relationship where upstream_component_id = $1`, id["a"]); n != 0 {
			t.Errorf("%d %s relationships outlived their upstream", n, ty)
		}
		if n := f.count(t, `select count(*) from relationship_history where relationship_type = $1 and change = 'deleted' and upstream_name = 'a' and downstream_name <> ''`, ty); n == 0 {
			t.Errorf("no %s relationship's history says it was deleted, naming both ends", ty)
		}
	}
}

// A relationship of a type that is not open reads nowhere a person looks: its
// table holds a copy of the dependencies, which their own routes still show
// (#3634). Making, ending or asking for one is refused as before.
func TestADependencyTypeReadsNowhereYet(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "display-1")
	var id string
	if err := f.conn.QueryRow(f.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		values ($1, '3', $2, 'hand') returning id::text`, f.rooms["pdu-1"], f.rooms["display-1"]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if l, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, allRelScopes()); err != nil || len(l.Relationships) != 0 || l.Hidden != 0 {
		t.Errorf("the fleet list = %+v, %v; want nothing", l, err)
	}
	if l, err := f.gw.ListComponentRelationships(f.ctx, "display-1", "", allRelScopes()); err != nil || len(l.Relationships) != 0 || l.Hidden != 0 {
		t.Errorf("the display's list = %+v, %v; want nothing", l, err)
	}
	if _, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{Type: "power"}, allRelScopes()); !errors.Is(err, storage.ErrRelationshipTypeUnknown) {
		t.Errorf("asking the fleet for power = %v, want ErrRelationshipTypeUnknown", err)
	}
	if _, err := f.gw.ListComponentRelationships(f.ctx, "display-1", "power", allRelScopes()); !errors.Is(err, storage.ErrRelationshipTypeUnknown) {
		t.Errorf("asking the display for power = %v, want ErrRelationshipTypeUnknown", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "power", Upstream: "pdu-1", UpstreamInstance: "4",
		DownstreamKind: "component", Downstream: "display-1"}, allRelScopes()); !errors.Is(err, storage.ErrRelationshipTypeUnknown) {
		t.Errorf("making one = %v, want ErrRelationshipTypeUnknown", err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, id, allRelScopes()); !errors.Is(err, storage.ErrRelationshipNotFound) {
		t.Errorf("ending one = %v, want ErrRelationshipNotFound", err)
	}
}

// relationship_proposal takes a proposal of every type the catalog lets
// discovery propose, with each end kind and each extra column those types
// have, and holds one row for each proposed relationship.
func TestAProposalCanBeOfEveryTypeThatAllowsOne(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "a", "b")
	var key string
	if err := f.conn.QueryRow(f.ctx, `select id::text from property_type where name = 'ucc-room-id'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	want := []string{"id", "relationship_type", "upstream_instance", "downstream_instance", "source", "evidence", "state", "created_at", "observed_at", "decided_at", "decided_by"}
	values := map[string]any{"key": key, "value": "D-1", "carries": "audio"}
	add := func(cols ...string) {
		for _, c := range cols {
			if !slices.Contains(want, c) {
				want = append(want, c)
			}
		}
	}
	propose := func(ty relationship.Type, downKind, downID string) string {
		cols := []string{"relationship_type", "upstream_component_id", "upstream_instance", relationship.EndColumn("downstream", downKind), "source"}
		args := []any{ty.Name, f.rooms["a"], "D-1", downID, "a-test"}
		for _, c := range ty.ExtraColumns {
			cols, args = append(cols, relationship.ExtraColumns[c].Name), append(args, values[c])
		}
		marks := make([]string, len(cols))
		for i := range cols {
			marks[i] = "$" + string(rune('1'+i))
		}
		return f.relate(t, `insert into relationship_proposal (`+strings.Join(cols, ", ")+`) values (`+strings.Join(marks, ", ")+`)`, args...)
	}
	for _, ty := range relationship.Catalog() {
		if !ty.Proposals {
			continue
		}
		for _, k := range ty.UpstreamKinds {
			add(relationship.EndColumn("upstream", k))
		}
		for _, c := range ty.ExtraColumns {
			add(relationship.ExtraColumns[c].Name)
		}
		for _, k := range ty.DownstreamKinds {
			add(relationship.EndColumn("downstream", k))
			down := f.rooms["b"]
			if k == "system" {
				down = f.rooms["room-a"]
			}
			if got := propose(ty, k, down); got != "" {
				t.Errorf("a %s proposal to a %s: refused by %s", ty.Name, k, got)
			}
			if got := propose(ty, k, down); got != "relationship_proposal_key" {
				t.Errorf("the same %s proposal to a %s again: refused by %q, want relationship_proposal_key", ty.Name, k, got)
			}
		}
	}
	rows, err := f.conn.Query(f.ctx, `select column_name from information_schema.columns where table_schema = 'public' and table_name = 'relationship_proposal' order by 1`)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		have = append(have, c)
	}
	rows.Close()
	sort.Strings(want)
	if !slices.Equal(have, want) {
		t.Errorf("relationship_proposal columns\n got %v\nwant %v", have, want)
	}

	insert := func(cols, vals string, args ...any) string {
		return f.relate(t, `insert into relationship_proposal (upstream_component_id, source, `+cols+`) values ('`+f.rooms["a"]+`', 'a-test', `+vals+`)`, args...)
	}
	for _, c := range []struct{ what, got, want string }{
		{"a type with no proposals", insert("relationship_type, downstream_component_id", "'containment', $1", f.rooms["b"]), "relationship_proposal_type_check"},
		{"no downstream", insert("relationship_type", "'host'"), "relationship_proposal_downstream_check"},
		{"both downstreams", insert("relationship_type, downstream_component_id, downstream_system_id", "'observation', $1, $2", f.rooms["b"], f.rooms["room-a"]), "relationship_proposal_downstream_check"},
		{"itself", insert("relationship_type, downstream_component_id", "'host', $1", f.rooms["a"]), "relationship_proposal_not_itself_check"},
		{"a signal that carries nothing", insert("relationship_type, downstream_component_id", "'signal', $1", f.rooms["b"]), "relationship_proposal_carries_check"},
		{"power that carries audio", insert("relationship_type, upstream_instance, downstream_component_id, carries", "'power', '8', $1, 'audio'", f.rooms["b"]), "relationship_proposal_carries_check"},
		{"a key with no value", insert("relationship_type, upstream_instance, downstream_component_id, key_id", "'observation', 'D-2', $1, $2", f.rooms["b"], key), "relationship_proposal_record_check"},
		{"decided with no time", insert("relationship_type, downstream_component_id, state", "'host', $1, 'accepted'", f.rooms["b"]), "relationship_proposal_decided_check"},
		{"an unknown state", insert("relationship_type, downstream_component_id, state, decided_at", "'host', $1, 'maybe', now()", f.rooms["b"]), "relationship_proposal_state_check"},
		{"empty text for no instance", insert("relationship_type, upstream_instance, downstream_component_id", "'connection', '', $1", f.rooms["b"]), "relationship_proposal_instance_check"},
	} {
		if c.got != c.want {
			t.Errorf("%s: refused by %q, want %q", c.what, c.got, c.want)
		}
	}
}

// TestDeletingADisplayKeepsWhatItsPowerCycleSetOnThePDU: a power cycle of a
// display is one command row on the display, whose intended value and settled
// reading are the PDU's. Deleting the display takes its command and its power
// relationship, and leaves the PDU's history (#3634).
func TestDeletingADisplayKeepsWhatItsPowerCycleSetOnThePDU(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "display-1")
	var rel string
	if err := f.conn.QueryRow(f.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		values ($1, '3', $2, 'hand') returning id::text`, f.rooms["pdu-1"], f.rooms["display-1"]).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	var command int64
	if err := f.conn.QueryRow(f.ctx, `with e as (insert into event (owner_kind, component_id, event_type_id)
			select 'component', $2::uuid, id from event_type order by name limit 1 returning id)
		insert into command (owner_kind, component_id, command_type_id, caused_event_id, relationship_type, relationship_id, target_kind, target_id, target_instance, via_component_id)
		select 'component', $2::uuid, (select id from command_type where name = 'set-outlet'), e.id, 'power', $3::uuid, 'component', $1::uuid, '3', $1::uuid from e returning id`,
		f.rooms["pdu-1"], f.rooms["display-1"], rel).Scan(&command); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`insert into command_hold (command_id, component_id) values ($2, (select id from component where name = 'display-1' and id <> $1::uuid))`,
		`insert into property (owner_kind, component_id, property_type_id, instance, value, provenance, source, command_id)
			select 'component', $1::uuid, id, '3', '"off"', 'intended', 'command', $2 from property_type where name = 'outlet-state'`,
		`insert into property (owner_kind, component_id, property_type_id, instance, value, provenance, source)
			select 'component', $1::uuid, id, '3', '"off"', 'observed', 'pdu-1/snmp' from property_type where name = 'outlet-state' and $2::bigint > 0`,
		`with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, instance)
				select id, 'component', $1::uuid, 'intended', 'command', '3' from metric_type where name = 'current' returning id)
			insert into metric_declared (series_id, ts, value, command_id) select id, now(), 1, $2 from s`,
	} {
		if _, err := f.conn.Exec(f.ctx, sql, f.rooms["pdu-1"], command); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	all := allRelScopes()
	if err := f.gw.DeleteComponent(f.ctx, f.actor, "display-1", all.ComponentRead, all.ComponentUpdate); err != nil {
		t.Fatalf("delete a display that was power cycled through its PDU: %v", err)
	}
	if n := f.count(t, `select count(*) from command where id = $1`, command); n != 0 {
		t.Error("the display's command outlived it")
	}
	if n := f.count(t, `select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where p.component_id = $1::uuid and pt.name = 'outlet-state' and p.instance = '3' and p.command_id is null`, f.rooms["pdu-1"]); n != 2 {
		t.Errorf("the PDU keeps %d outlet rows, want the one the command set and the one it read", n)
	}
	if n := f.count(t, `select count(*) from metric_declared d join metric_series s on s.id = d.series_id where s.component_id = $1::uuid and d.command_id is null`, f.rooms["pdu-1"]); n != 1 {
		t.Errorf("the PDU keeps %d intended metric rows, want 1", n)
	}
	if h := f.relHistory(t, rel); !slices.Equal(h, []string{"power:created:pdu-1:display-1", "power:deleted:pdu-1:display-1"}) {
		t.Errorf("the power relationship's history = %v", h)
	}
}
