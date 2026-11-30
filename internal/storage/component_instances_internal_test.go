package storage

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

func TestNaturalCompareCountsDigitRunsAsNumbers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2", "10", -1},
		{"10", "2", 1},
		{"ge-0/0/9", "ge-0/0/10", -1},
		{"a", "b", -1},
		{"port1", "port1", 0},
		{"port", "port1", -1},
		{"", "1", -1},
		{"intake", "exhaust", 1},
	} {
		if got := naturalCompare(c.a, c.b); got != c.want {
			t.Errorf("naturalCompare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestReduceKeyInstances(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	at := func(m int) *time.Time { x := t0.Add(time.Duration(m) * time.Minute); return &x }
	v := func(s string) json.RawMessage { return json.RawMessage(fmt.Sprintf("%q", s)) }
	tables := []readTable{{InstanceTable: InstanceTable{Endpoint: "snmp", Poll: "outlets", Expiry: 2 * time.Hour}, emits: []string{"outlet-state"}}}
	ps := []instancePerspective{
		// Outlet 1, read by two observers: live, the newer value shown, both named.
		{Instance: "1", Observer: "snmp", Value: v("on"), TS: *at(1), Live: true, RowPresence: PresenceLive, RowEndpoint: "snmp", RowPoll: "outlets", LastObservedAt: at(1)},
		{Instance: "1", Observer: "http", Value: v("off"), TS: *at(2), Live: true},
		// Outlet 2, missing on its table.
		{Instance: "2", Observer: "snmp", Value: v("off"), TS: *at(0), RowPresence: PresenceMissing, RowEndpoint: "snmp", RowPoll: "outlets", LastObservedAt: at(0), MissingSince: at(1)},
		// Outlet 3, missing on one table and live through another observer: live.
		{Instance: "3", Observer: "snmp", Value: v("on"), TS: *at(0), RowPresence: PresenceMissing, RowEndpoint: "snmp", RowPoll: "outlets", LastObservedAt: at(0), MissingSince: at(1)},
		{Instance: "3", Observer: "http", Value: v("on"), TS: *at(1), Live: true},
		// Outlet 4, ended; outlet 5, a retired observer's frozen reading.
		{Instance: "4", Observer: "snmp", Value: v("on"), TS: *at(0), RowPresence: PresenceEnded, RowEndpoint: "snmp", RowPoll: "outlets", LastObservedAt: at(0)},
		{Instance: "5", Observer: "telnet", Value: v("on"), TS: *at(0)},
		// Outlet 12, missing on a table this read no longer holds: the default expiry.
		{Instance: "12", Observer: "telnet", Value: v("on"), TS: *at(0), RowPresence: PresenceMissing, RowEndpoint: "telnet", RowPoll: "gone", LastObservedAt: at(0), MissingSince: at(1)},
	}
	k := reduceKeyInstances("outlet-state", "property", ps, tables)
	var got []string
	for _, in := range k.Instances {
		got = append(got, in.Instance+":"+in.Presence)
	}
	if fmt.Sprint(got) != "[1:live 3:live 2:missing 12:missing]" {
		t.Fatalf("instances %v, want [1:live 3:live 2:missing 12:missing]", got)
	}
	if !k.Table || len(k.Tables) != 1 || k.Tables[0].Poll != "outlets" {
		t.Fatalf("the key's table: %+v", k)
	}
	one := k.Instances[0]
	if string(one.Value) != `"off"` || one.Source != "http" || fmt.Sprint(one.Sources) != "[http snmp]" || one.TablePoll != "outlets" || !one.LastObservedAt.Equal(*at(1)) {
		t.Fatalf("outlet 1: want the newest live value, both observers newest first, its row's last observed, got %+v", one)
	}
	two := k.Instances[2]
	if two.Expiry != 2*time.Hour || two.EndsAt == nil || !two.EndsAt.Equal(at(0).Add(2*time.Hour)) || !two.MissingSince.Equal(*at(1)) {
		t.Fatalf("outlet 2: want its end at last observed plus its table's expiry, got %+v", two)
	}
	if twelve := k.Instances[3]; twelve.Expiry != driver.DefaultTableExpiry || !twelve.EndsAt.Equal(at(0).Add(driver.DefaultTableExpiry)) {
		t.Fatalf("outlet 12: want the default expiry, got %+v", twelve)
	}

	// A key no table emits and no row of which is a table's is no table key.
	plain := reduceKeyInstances("icmp-rtt", "metric", []instancePerspective{{Instance: "snmp", Observer: "snmp", Live: true, Endpoint: true}}, tables)
	if plain.Table || len(plain.Instances) != 1 || !plain.Instances[0].Endpoint {
		t.Fatalf("a probe key: %+v", plain)
	}
}

// The architect's ruling of 2026-11-29 on #2889: a key is drawn as an
// instance table only when a table reads it or a driver declares its static
// instances (name[x]); a probe key's per-endpoint instances and a
// self-monitoring key's per-route ones are not. A named key is read whenever
// it has an instance.
func TestDrawnAsTable(t *testing.T) {
	t.Parallel()
	two := []KeyInstance{{Instance: "http"}, {Instance: "snmp"}}
	for _, c := range []struct {
		name  string
		k     KeyInstances
		named bool
		want  bool
	}{
		{"a table's key", KeyInstances{Table: true, Instances: two[:1]}, false, true},
		{"a static key", KeyInstances{Static: true, Instances: two}, false, true},
		{"a probe key per endpoint", KeyInstances{Instances: two}, false, false},
		{"a probe key, named", KeyInstances{Instances: two}, true, true},
		{"no instance at all", KeyInstances{Table: true}, true, false},
	} {
		if got := drawnAsTable(c.k, c.named); got != c.want {
			t.Errorf("%s: drawnAsTable = %v, want %v", c.name, got, c.want)
		}
	}
}

// A key's polls are the table reads that emit it and the polls declaring its
// static instances, never a scalar poll that also emits it (the review of
// #2910): a scalar poll is no table, so it must not split the key's table.
func TestPollsEmittingListsTableReadsAndStaticPollsAlone(t *testing.T) {
	t.Parallel()
	spec := driver.Spec{Polls: []driver.Poll{
		{Name: "ports", Row: "port", Request: driver.Request{Walk: &driver.Walk{Columns: []string{"1.3.6.1.2.1.2.2.1.8"}}},
			Emits: []driver.Emit{{Name: "link-speed"}, {Name: "link-state"}}},
		{Name: "summary", Emits: []driver.Emit{{Name: "link-state"}, {Name: "uptime"}}},
		{Name: "fans", Row: "fan", Emits: []driver.Emit{{Name: "fan-speed[intake]"}, {Name: "fan-speed[exhaust]"}}},
	}}
	got := pollsEmitting("snmp", spec)
	if fmt.Sprint(got["link-state"]) != "[{snmp ports port 1}]" || fmt.Sprint(got["link-speed"]) != "[{snmp ports port 0}]" {
		t.Fatalf("the table's keys: %v", got)
	}
	if _, ok := got["uptime"]; ok {
		t.Fatalf("a scalar poll's key listed: %v", got["uptime"])
	}
	if fmt.Sprint(got["fan-speed"]) != "[{snmp fans fan 0}]" {
		t.Fatalf("a static key: %v, want the fans poll once", got["fan-speed"])
	}
}

// A refusal names a table's rows as a reader counts them, the first twenty
// and then how many more (the architect's ruling of 2026-11-30 on #2910).
func TestListedRowsCountsPastTwenty(t *testing.T) {
	t.Parallel()
	if got := listedRows([]string{"10", "2", "1"}); got != "1, 2, 10" {
		t.Fatalf("three rows: %q", got)
	}
	var many []string
	for i := 48; i >= 1; i-- {
		many = append(many, fmt.Sprint(i))
	}
	if got := listedRows(many); got != "1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20 and 28 more" {
		t.Fatalf("48 rows: %q", got)
	}
	if got := listedRows(nil); got != "no rows" {
		t.Fatalf("no rows: %q", got)
	}
}
