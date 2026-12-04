package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The instance read (#2889, ADR-2877's Consequences): a component's keys
// with more than one instance, or read from a table, each with its live and
// missing instances (an ended one is gone), the latest value, who saw it,
// and for a missing row since when and when it ends unless it returns.
// Gated and scoped as the component's property reads.

// outletTableSpec reads an outlet table, each row's state a property and its
// draw a metric, beside a plain identity poll of the component's own value.
var outletTableSpec = []byte(`{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [
		{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/outlets"},
			"records": "outlets", "row": "outlet", "instance": {"jsonpath": "id"}, "expiry": "48h",
			"emits": [{"name": "outlet-state", "extract": {"jsonpath": "state"}}, {"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]},
		{"name": "identity", "schedule": {"every": "5m"}, "request": {"path": "/about"},
			"emits": [{"name": "firmware-version", "extract": {"jsonpath": "fw"}}]}]}`)

// readOutlets lands one complete read of the outlet table: a state and a
// draw per row named, in order.
func (f *tableFixture) readOutlets(t *testing.T, states map[string]string, order ...string) {
	t.Helper()
	f.seq++
	ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
	w := storage.OutpostWriter(f.compID, "http")
	w.Outpost = f.outpost
	g := storage.IngestGroup{TaskID: f.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for i, in := range order {
		g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "outlet-state",
			Instance: in, Source: "http", Value: states[in], TS: ts})
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed",
			Instance: in, Source: "http", Value: float64(1000 + i), TS: ts})
	}
	res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("outlets-%d", f.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land read %d: %+v %v", f.seq, res, err)
	}
}

// failedRead lands a read of the outlet table that did not complete: its
// task's collection-failed and no table read, which marks the table stale.
func (f *tableFixture) failedRead(t *testing.T) {
	t.Helper()
	f.seq++
	ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
	w := storage.OutpostWriter(f.compID, "http")
	w.Outpost = f.outpost
	g := storage.IngestGroup{TaskID: f.task, Writer: w, Events: []storage.EventWrite{{OwnerKind: "component", OwnerID: f.compID,
		Key: "collection-failed", Instance: "http", Origin: "caught", Message: "timed out", Source: "http", TS: ts}}}
	res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("outlets-%d", f.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land failed read %d: %+v %v", f.seq, res, err)
	}
}

type keyInstanceWire struct {
	Instance       string          `json:"instance"`
	Value          json.RawMessage `json:"value"`
	TS             time.Time       `json:"ts"`
	Source         string          `json:"source"`
	Sources        []string        `json:"sources"`
	Presence       string          `json:"presence"`
	Endpoint       bool            `json:"endpoint"`
	TableEndpoint  string          `json:"table_endpoint"`
	TablePoll      string          `json:"table_poll"`
	LastObservedAt *time.Time      `json:"last_observed_at"`
	MissingSince   *time.Time      `json:"missing_since"`
	ExpirySeconds  int64           `json:"expiry_seconds"`
	EndsAt         *time.Time      `json:"ends_at"`
}

type instanceTableWire struct {
	Endpoint      string     `json:"endpoint"`
	Poll          string     `json:"poll"`
	ExpirySeconds int64      `json:"expiry_seconds"`
	ReadAt        time.Time  `json:"read_at"`
	StaleSince    *time.Time `json:"stale_since"`
}

type keyInstancesWire struct {
	Key       string              `json:"key"`
	Lane      string              `json:"lane"`
	Label     string              `json:"label"`
	DataType  string              `json:"data_type"`
	Table     bool                `json:"table"`
	Static    bool                `json:"static"`
	Tables    []instanceTableWire `json:"tables"`
	Polls     []keyPollWire       `json:"polls"`
	Instances []keyInstanceWire   `json:"instances"`
}

type keyPollWire struct {
	Endpoint string `json:"endpoint"`
	Poll     string `json:"poll"`
	Row      string `json:"row"`
}

// instances reads the component's instance read as tok, with query appended.
func (f *tableFixture) instances(t *testing.T, tok, query string) map[string]keyInstancesWire {
	t.Helper()
	out := map[string]keyInstancesWire{}
	for _, k := range f.instanceKeys(t, tok, query) {
		out[k.Key] = k
	}
	return out
}

// instanceKeys is the instance read's keys in the order it lists them.
func (f *tableFixture) instanceKeys(t *testing.T, tok, query string) []keyInstancesWire {
	t.Helper()
	var body struct {
		Component string             `json:"component"`
		Keys      []keyInstancesWire `json:"keys"`
	}
	raw := f.c.do(tok, http.MethodGet, "/components/"+f.comp+"/instances"+query, nil, http.StatusOK)
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode instances: %v (%s)", err, raw)
	}
	if body.Component != f.comp {
		t.Fatalf("the read names the component %q, want %q", body.Component, f.comp)
	}
	return body.Keys
}

func instanceNames(k keyInstancesWire) []string {
	var out []string
	for _, in := range k.Instances {
		out = append(out, in.Instance+":"+in.Presence)
	}
	return out
}

func TestTheInstanceReadListsLiveThenMissingRowsAndLeavesEndedOnesOut(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, outletTableSpec)
	f.readOutlets(t, map[string]string{"1": "on", "2": "off", "3": "on", "10": "on"}, "1", "2", "3", "10")
	f.readOutlets(t, map[string]string{"1": "on", "3": "on", "10": "off"}, "1", "3", "10")
	f.c.do(f.operator, http.MethodDelete, f.endPath(f.comp, "3"), nil, http.StatusNoContent)

	keys := f.instances(t, f.viewer, "")
	if _, ok := keys["firmware-version"]; ok {
		t.Fatalf("a key with only the component's own value is no instance table: %+v", keys)
	}
	for _, name := range []string{"outlet-state", "fan-speed"} {
		k, ok := keys[name]
		if !ok {
			t.Fatalf("%s: want it listed, got %+v", name, keys)
		}
		// Live first in the order a reader counts (1, 10), then the missing
		// row; outlet 3, ended by the operator, is gone.
		if got := fmt.Sprint(instanceNames(k)); got != "[1:live 10:live 2:missing]" {
			t.Fatalf("%s: instances %s, want [1:live 10:live 2:missing]", name, got)
		}
		if !k.Table || len(k.Tables) != 1 || k.Tables[0].Endpoint != "http" || k.Tables[0].Poll != "ports" ||
			k.Tables[0].ExpirySeconds != 48*3600 || k.Tables[0].ReadAt.IsZero() || k.Tables[0].StaleSince != nil {
			t.Fatalf("%s: want its one fresh table named with its 48h expiry, got %+v", name, k.Tables)
		}
	}
	os := keys["outlet-state"]
	if os.Lane != "property" || os.DataType != "string" || os.Label != "Outlet State" || keys["fan-speed"].Lane != "metric" {
		t.Fatalf("the keys' lanes and catalog facts: %+v / %+v", os, keys["fan-speed"])
	}
	live := os.Instances[1]
	if string(live.Value) != `"off"` || live.Source != "http" || fmt.Sprint(live.Sources) != "[http]" ||
		live.LastObservedAt == nil || live.MissingSince != nil || live.EndsAt != nil || live.TablePoll != "ports" {
		t.Fatalf("outlet 10, live: want its latest value, its observer and when it was last observed, got %+v", live)
	}
	gone := os.Instances[2]
	if string(gone.Value) != `"off"` || gone.MissingSince == nil || gone.LastObservedAt == nil ||
		!gone.MissingSince.After(*gone.LastObservedAt) || gone.ExpirySeconds != 48*3600 ||
		gone.EndsAt == nil || !gone.EndsAt.Equal(gone.LastObservedAt.Add(48*time.Hour)) ||
		gone.TableEndpoint != "http" || gone.TablePoll != "ports" {
		t.Fatalf("outlet 2, missing: want its last value, since when, and its end at last observed plus the expiry, got %+v", gone)
	}

	// A read that fails marks the table stale and changes no row.
	f.failedRead(t)
	keys = f.instances(t, f.viewer, "")
	if k := keys["outlet-state"]; k.Tables[0].StaleSince == nil || fmt.Sprint(instanceNames(k)) != "[1:live 10:live 2:missing]" {
		t.Fatalf("a failed read: want the table stale and its rows as they were, got %+v", k)
	}
}

func TestTheInstanceReadNamesOneKeyAndIsScopedAsTheComponent(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, outletTableSpec)
	f.readOutlets(t, map[string]string{"1": "on", "2": "off"}, "1", "2")

	keys := f.instances(t, f.viewer, "?key=outlet-state")
	if len(keys) != 1 || fmt.Sprint(instanceNames(keys["outlet-state"])) != "[1:live 2:live]" {
		t.Fatalf("?key=outlet-state: want that key alone, got %+v", keys)
	}
	// A key the component holds no observed value of reads as no key.
	if keys := f.instances(t, f.viewer, "?key=voltage"); len(keys) != 0 {
		t.Fatalf("?key=voltage: want nothing, got %+v", keys)
	}
	// An operator of another component cannot see this one: not disclosed.
	f.c.do(f.elsewhere, http.MethodGet, "/components/"+f.comp+"/instances", nil, http.StatusNotFound)
	// A component that does not exist is not found.
	f.c.do(f.viewer, http.MethodGet, "/components/no-such-thing/instances", nil, http.StatusNotFound)
}

// twoTablesSpec reads two tables on one endpoint whose rows share names (an
// outlet table and a sensor table, each 1..N), each emitting its own key.
var twoTablesSpec = []byte(`{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [
		{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/outlets"},
			"records": "outlets", "row": "outlet", "instance": {"jsonpath": "id"},
			"emits": [{"name": "outlet-state", "extract": {"jsonpath": "state"}}]},
		{"name": "sensors", "schedule": {"every": "30s"}, "request": {"path": "/sensors"},
			"records": "sensors", "row": "sensor", "instance": {"jsonpath": "id"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)

// A missing row of one table is missing even when another table of the same
// endpoint still sees a row of that name: each key is read against the
// tables that emit it (the review of #2889).
func TestAMissingRowStaysMissingBesideAnotherTablesLiveRowOfItsName(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, twoTablesSpec)
	var sensors string
	if err := f.conn.QueryRow(f.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and t.spec->>'function' = 'sensors'`, f.compID).Scan(&sensors); err != nil {
		t.Fatalf("the sensors poll's task: %v", err)
	}
	land := func(task string, props map[string]string, metrics map[string]float64, order ...string) {
		t.Helper()
		f.seq++
		ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
		w := storage.OutpostWriter(f.compID, "http")
		w.Outpost = f.outpost
		g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
		for _, in := range order {
			if v, ok := props[in]; ok {
				g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "outlet-state", Instance: in, Source: "http", Value: v, TS: ts})
			}
			if v, ok := metrics[in]; ok {
				g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed", Instance: in, Source: "http", Value: v, TS: ts})
			}
		}
		res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("two-%d", f.seq), Groups: []storage.IngestGroup{g}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land read %d: %+v %v", f.seq, res, err)
		}
	}
	land(f.task, map[string]string{"1": "on", "2": "on"}, nil, "1", "2")
	land(f.task, map[string]string{"2": "on"}, nil, "2")
	land(sensors, nil, map[string]float64{"1": 900, "2": 950}, "1", "2")

	k := f.instances(t, f.viewer, "")["outlet-state"]
	if got := fmt.Sprint(instanceNames(k)); got != "[2:live 1:missing]" {
		t.Fatalf("outlet-state: %s, want [2:live 1:missing]", got)
	}
	if k.Instances[1].TablePoll != "ports" {
		t.Fatalf("outlet 1's row: want the ports table's, got %+v", k.Instances[1])
	}
}

// staticSpec declares a fan's two static instances (#1252) on a plain poll.
var staticSpec = []byte(`{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [
		{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"emits": [{"name": "fan-speed[intake]", "extract": {"jsonpath": "intake"}}, {"name": "fan-speed[exhaust]", "extract": {"jsonpath": "exhaust"}}]}]}`)

// A key a driver declares static instances of is drawn as a table, and says
// so (the architect's ruling of 2026-11-29 on #2889).
func TestAStaticKeyIsReadAsAnInstanceTable(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, staticSpec)
	ts := time.Now().UTC()
	w := storage.OutpostWriter(f.compID, "http")
	w.Outpost = f.outpost
	g := storage.IngestGroup{TaskID: f.task, Writer: w, Metrics: []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed", Instance: "intake", Source: "http", Value: 1200, TS: ts},
		{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed", Instance: "exhaust", Source: "http", Value: 1300, TS: ts}}}
	if res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "fans-1", Groups: []storage.IngestGroup{g}}); err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	k, ok := f.instances(t, f.viewer, "")["fan-speed"]
	if !ok || !k.Static || k.Table || fmt.Sprint(instanceNames(k)) != "[exhaust:live intake:live]" {
		t.Fatalf("fan-speed: want a static key's two instances, got %+v", k)
	}
}

// A table read names its row (#2889, the architect's ruling of 2026-11-29 on
// #2910): each key says which polls read it and the noun each poll's row
// takes, so the console draws one table per table read, its column named by
// the noun ("Outlet") or "Instance" when the poll declares none; and the keys
// come in the order their poll emits them (the table's columns), not by name.
func TestTheInstanceReadNamesEachKeysPollAndItsRowNoun(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, outletTableSpec)
	f.readOutlets(t, map[string]string{"1": "on", "2": "off"}, "1", "2")
	keys := f.instanceKeys(t, f.viewer, "")
	var order []string
	for _, k := range keys {
		order = append(order, k.Key)
		if fmt.Sprint(k.Polls) != "[{http ports outlet}]" {
			t.Fatalf("%s: polls %+v, want the ports poll on http naming its row outlet", k.Key, k.Polls)
		}
	}
	if fmt.Sprint(order) != "[outlet-state fan-speed]" {
		t.Fatalf("the keys %v, want the ports poll's emit order [outlet-state fan-speed]", order)
	}
	// A poll that names no rows (static instances) may declare no noun: the
	// console says Instance. A table read always declares one (#3092).
	g := newTableFixtureSpec(t, staticSpec)
	gts := time.Now().UTC()
	gw := storage.OutpostWriter(g.compID, "http")
	gw.Outpost = g.outpost
	ggrp := storage.IngestGroup{TaskID: g.task, Writer: gw, Metrics: []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: g.compID, Key: "fan-speed", Instance: "intake", Source: "http", Value: 1200, TS: gts}}}
	if res, err := g.gw.LandBatch(g.ctx, storage.IngestBatch{BatchID: "fans-0", Groups: []storage.IngestGroup{ggrp}}); err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	if k := g.instances(t, g.viewer, "")["fan-speed"]; fmt.Sprint(k.Polls) != "[{http ports }]" {
		t.Fatalf("no row declared: polls %+v, want the ports poll with no noun", k.Polls)
	}
	// A static key names the poll that emits it, and that poll's noun.
	h := newTableFixtureSpec(t, bytes.Replace(staticSpec, []byte(`"request": {"path": "/fans"},`), []byte(`"request": {"path": "/fans"}, "row": "fan",`), 1))
	ts := time.Now().UTC()
	w := storage.OutpostWriter(h.compID, "http")
	w.Outpost = h.outpost
	grp := storage.IngestGroup{TaskID: h.task, Writer: w, Metrics: []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: h.compID, Key: "fan-speed", Instance: "intake", Source: "http", Value: 1200, TS: ts}}}
	if res, err := h.gw.LandBatch(h.ctx, storage.IngestBatch{BatchID: "fans-1", Groups: []storage.IngestGroup{grp}}); err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	if k := h.instances(t, h.viewer, "")["fan-speed"]; !k.Static || fmt.Sprint(k.Polls) != "[{http ports fan}]" {
		t.Fatalf("a static key: polls %+v, want the ports poll naming its row fan", k.Polls)
	}
}
