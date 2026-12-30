package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The ports read (#3808): GET /components/{name}/ports lists each row of a
// poll the component's driver declares as ports, with every value reported
// under it and what is plugged into it. Gated by component:read and scoped
// like every component read: an out-of-scope component is a non-disclosing
// 404, and a plugged-in component its reader cannot read is left out.

// portDeclSpec reads a port table whose rows are RJ45 ports carrying
// network, each reporting its link.
var portDeclSpec = []byte(`{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"polls": [{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/ports"},
		"records": "ports", "row": "port", "instance": {"jsonpath": "id"},
		"port": {"type": "rj45", "protocols": ["network"]},
		"emits": [{"name": "link-state", "extract": {"jsonpath": "link"}}, {"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)

type portWire struct {
	Name      string `json:"name"`
	Row       string `json:"row"`
	Type      string `json:"type"`
	TypeLabel string `json:"type_label"`
	Protocols []struct {
		Name, Label, Fact string
	} `json:"protocols"`
	Presence string `json:"presence"`
	StateKey string `json:"state_key"`
	Values   []struct {
		Key   string          `json:"key"`
		Lane  string          `json:"lane"`
		Value json.RawMessage `json:"value"`
	} `json:"values"`
	Rows      []json.RawMessage `json:"rows"`
	PluggedIn []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Label       string `json:"label"`
		SystemLabel string `json:"system_label"`
		Kind        string `json:"kind"`
	} `json:"plugged_in"`
}

func (f *tableFixture) landLinks(t *testing.T, links map[string]string, order ...string) {
	t.Helper()
	f.seq++
	ts := time.Now().UTC().Add(time.Duration(f.seq-100) * time.Minute)
	w := storage.OutpostWriter(f.compID, "http")
	w.Outpost = f.outpost
	g := storage.IngestGroup{TaskID: f.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for i, in := range order {
		g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "link-state",
			Instance: in, Source: "http", Value: links[in], TS: ts})
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: f.compID, Key: "fan-speed",
			Instance: in, Source: "http", Value: float64(1000 + i), TS: ts})
	}
	res, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("links-%d", f.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land links %d: %+v %v", f.seq, res, err)
	}
}

func (f *tableFixture) ports(t *testing.T, user string, want int) []portWire {
	t.Helper()
	var out struct {
		Component string     `json:"component"`
		Ports     []portWire `json:"ports"`
	}
	body := f.c.do(user, http.MethodGet, "/components/"+f.comp+"/ports", nil, want)
	if want != http.StatusOK {
		return nil
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode ports: %v (%s)", err, body)
	}
	if out.Component != f.comp {
		t.Fatalf("component = %q, want %q", out.Component, f.comp)
	}
	return out.Ports
}

func TestTheAPIListsAComponentsPortsScopedAsTheComponent(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, portDeclSpec)
	f.landLinks(t, map[string]string{"ge1": "up", "ge2": "down"}, "ge1", "ge2")
	all := scope.Set{All: true}
	sys := "room-p"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: sys, Label: "Room P"}, all, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "cam-p", Label: "Camera", SystemName: &sys}, all, all, all, all, all); err != nil {
		t.Fatalf("create camera: %v", err)
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "cam-p", storagetest.Link{Upstream: f.comp, Kind: connection.KindNetworkLink, Port: "ge2"}, all); err != nil {
		t.Fatalf("plug the camera into ge2: %v", err)
	}

	ports := f.ports(t, f.viewer, http.StatusOK)
	if len(ports) != 2 || ports[0].Name != "ge1" || ports[1].Name != "ge2" {
		t.Fatalf("ports = %+v, want ge1 and ge2", ports)
	}
	ge2 := ports[1]
	if ge2.Type != "rj45" || ge2.TypeLabel != "RJ45" || ge2.Row != "port" || ge2.Presence != "live" || ge2.StateKey != "link-state" ||
		len(ge2.Protocols) != 1 || ge2.Protocols[0].Label != "Network" || ge2.Protocols[0].Fact != "link" {
		t.Fatalf("ge2 = %+v", ge2)
	}
	if len(ge2.Values) != 2 || ge2.Values[0].Key != "link-state" || string(ge2.Values[0].Value) != `"down"` || ge2.Values[1].Lane != "metric" {
		t.Fatalf("ge2 values = %+v, want its link and its fan speed", ge2.Values)
	}
	if ge2.Rows == nil || len(ge2.PluggedIn) != 1 || ge2.PluggedIn[0].Name != "cam-p" || ge2.PluggedIn[0].Label != "Camera" ||
		ge2.PluggedIn[0].SystemLabel != "Room P" || ge2.PluggedIn[0].Kind != connection.KindNetworkLink || ge2.PluggedIn[0].ID == "" {
		t.Fatalf("ge2 rows %v, plugged in %+v; want an empty rows list and the camera in Room P", ge2.Rows, ge2.PluggedIn)
	}

	// A reader of the switch alone is not told what is plugged in.
	switchOnly := userWithGrants(t, f.ctx, f.dsn, "switch-only", []grant{{role: "viewer", scopeKind: "component", scopeID: f.compID}})
	if got := f.ports(t, switchOnly, http.StatusOK); len(got) != 2 || len(got[1].PluggedIn) != 0 {
		t.Fatalf("a switch-only reader's ge2 = %+v, want nothing plugged in shown", got)
	}
	// A reader of another component is not told the switch exists.
	f.ports(t, f.elsewhere, http.StatusNotFound)
}
