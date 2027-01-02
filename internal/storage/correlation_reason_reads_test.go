package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// A reason read along a chain is withheld for a hidden component in the middle
// of it: one a strip between the alarm and its cause also powers.
func TestAReasonIsWithheldForAHiddenComponentAlongTheWay(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	for _, name := range []string{"strip-a", "strip-b", "lamp-1", "mic-1", "far-1"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[name] = c.ID
	}
	for _, e := range []struct{ dep, up, port string }{
		{"strip-a", "pdu-1", "3"}, {"strip-b", "strip-a", "1"}, {"lamp-1", "strip-a", "2"}, {"mic-1", "strip-b", "1"},
	} {
		if _, err := storagetest.Connect(r.ctx, r.gw, "", e.dep, storagetest.Link{Upstream: e.up, Kind: connection.KindPowerCord, Port: e.port}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	pdu := r.stops(t, "pdu-1", 0)
	mic := r.stops(t, "mic-1", 0)
	if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = $2, cause_alarm_id = $2, cause_component_id = $3,
		correlation_rule_id = (select id from correlation_rule where name = 'upstream-down') where id = $1`, mic.ID, pdu.ID, r.comps["strip-b"]); err != nil {
		t.Fatal(err)
	}
	for hidden, want := range map[string]bool{"lamp-1": true, "core-1": true, "far-1": false} {
		var ids []string
		for name, id := range r.comps {
			if name != hidden {
				ids = append(ids, id)
			}
		}
		got, err := r.gw.ReasonReads(r.ctx, []string{mic.ID}, scope.Set{IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		if got[mic.ID] != want {
			t.Errorf("%s hidden: withheld = %v, want %v", hidden, got[mic.ID], want)
		}
	}
}

// A component two steps out counts: the other feed of one the PDU powers, and a
// peer on the PDU's switch, which the rules read though "Upstream down" was
// named.
func TestAReasonIsWithheldForAHiddenComponentTwoStepsOut(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "ups-1"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.comps["ups-1"] = c.ID
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "tv-1", storagetest.Link{Upstream: "ups-1", Kind: connection.KindPowerCord, Port: "1"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.stops(t, "pdu-1", 0)
	cam := r.stops(t, "cam-1", 0)
	if got := r.reason(t, cam); got != "pdu-1 upstream-down" {
		t.Fatalf("reason = %q", got)
	}
	for hidden, want := range map[string]bool{"": false, "ups-1": true, "peer-1": true, "tv-1": true, "core-1": true} {
		var ids []string
		for name, id := range r.comps {
			if name != hidden {
				ids = append(ids, id)
			}
		}
		got, err := r.gw.ReasonReads(r.ctx, []string{cam.ID}, scope.Set{IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		if got[cam.ID] != want {
			t.Errorf("%q hidden: withheld = %v, want %v", hidden, got[cam.ID], want)
		}
	}
}

// A reader who may open no component at all is asked too, and is told no rule:
// every component the reason was read from is hidden from them.
func TestAReasonIsWithheldFromAReaderWhoMayOpenNoComponent(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.stops(t, "pdu-1", 0)
	cam := r.stops(t, "cam-1", 0)
	if got := r.reason(t, cam); got != "pdu-1 upstream-down" {
		t.Fatalf("reason = %q", got)
	}
	got, err := r.gw.ReasonReads(r.ctx, []string{cam.ID}, scope.Set{})
	if err != nil {
		t.Fatal(err)
	}
	if !got[cam.ID] {
		t.Errorf("withheld = %v, want true: the reader may open none of what the rule read", got[cam.ID])
	}
}

// A reader who may not open everything lists many alarms on one busy switch: the
// others on it are looked at once, not once for each alarm.
func TestQueryCostOfWithholdingReasonsOnABusySwitch(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "say which reasons a scoped reader is not told",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'strip']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name <> 'core'`))
			db.Exec(t, `with made as (
					insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
					select s.id, c.id, 'power-cord', 'power-cord', false, 'hand' from component c join component s on s.name = 'strip' where c.name like 'leaf-%'
					returning id, from_component_id, to_component_id
				), carried as (
					insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'ac_power', 'forward', 'from' from made
				)
				insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
				select id, 'ac_power', from_component_id, to_component_id, false from made`)
			db.Exec(t, unreachableSQL, `strip`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set correlation_rule_id = r.id, root_alarm_id = s.id, cause_alarm_id = s.id, cause_component_id = s.component_id
				from correlation_rule r, alarm s join component sc on sc.id = s.component_id and sc.name = 'strip'
				where r.name = 'upstream-down' and alarm.id <> s.id`)
			var alarms, open []string
			for _, q := range []struct {
				to  *[]string
				sql string
			}{{&alarms, `select array_agg(id::text) from alarm where root_alarm_id is not null`}, {&open, `select array_agg(id::text) from component`}} {
				if err := db.Conn.QueryRow(ctx, q.sql).Scan(q.to); err != nil {
					t.Fatal(err)
				}
			}
			db.Exec(t, `vacuum analyze`)
			return func() error {
				_, err := gw.ReasonReads(ctx, alarms, scope.Set{IDs: open})
				return err
			}
		},
		Verify: func(testing.TB, *querycost.DB, int) {},
	})
}
