package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type identityRead struct {
	Keys     []glanceKey `json:"keys"`
	Identity []struct {
		Key, Lane, Label string
		Value            any         `json:"value"`
		Origin           *originBody `json:"value_origin"`
		Reported         any         `json:"reported"`
		ReportedOrigin   *originBody `json:"reported_origin"`
	} `json:"identity"`
}

func (r *originRig) identity(t *testing.T, tok, ref string) identityRead {
	t.Helper()
	var g identityRead
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/views/components/"+ref+"/glance", nil, http.StatusOK), &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g identityRead) line() string {
	var out []string
	for _, i := range g.Identity {
		v, _ := json.Marshal(i.Value)
		out = append(out, i.Key+"="+string(v))
	}
	return strings.Join(out, " ")
}

// identitySpec is one poll emitting what can identify a component, and the list
// of what does.
func identitySpec(stars, identity []string) map[string]any {
	emits := []map[string]any{}
	for _, k := range []string{"serial-number", "hostname", "ip-address", "mac-address", "call-state"} {
		emits = append(emits, map[string]any{"name": k, "extract": map[string]any{"jsonpath": k}})
	}
	return map[string]any{"version": 1, "transport": "http", "stars": stars, "identity": identity,
		"inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls":  []map[string]any{{"name": "about", "schedule": map[string]any{"every": "30s"}, "request": map[string]any{"path": "/about"}, "emits": emits}}}
}

// A component's glance says which component it is (#4039): the keys its own
// driver lists, then a platform's for the values it reports, each with where it
// came from; what someone typed beside what is reported; and the default when no
// driver lists any. component:read alone reads it.
func TestComponentGlanceSaysWhichComponentItIs(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `insert into role (name, official, permissions, inherits) values ('identity-reader', false, $1, '{}')`, []string{"component:read"}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	r.c.do(r.owner, http.MethodPost, "/drivers", map[string]any{"name": "box-web", "label": "Box", "spec": identitySpec([]string{"call-state"}, []string{"hostname", "serial-number"})}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/drivers", map[string]any{"name": "cloud-web", "label": "Cloud", "spec": identitySpec(nil, []string{"serial-number", "mac-address"})}, http.StatusCreated)
	for comp, drv := range map[string]string{"box": "box-web", "cloud": "cloud-web", "bare": ""} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		if drv == "" {
			continue
		}
		if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Inputs: map[string]string{"host": "10.0.0.7"}}, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component", Downstream: "box", Key: "serial-number", Value: "SN-1"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}); err != nil {
		t.Fatal(err)
	}
	box, cloud := r.componentID(t, "box"), r.componentID(t, "cloud")
	reader := userWithGrants(t, r.ctx, r.dsn, "identity-reader", []grant{{role: "identity-reader", scopeKind: "component", scopeID: box}})

	if got := r.identity(t, r.owner, "box"); got.Identity == nil || len(got.Identity) != 0 {
		t.Fatalf("nothing reported yet: %+v, want an empty list", got.Identity)
	}

	r.push(t, map[string]any{"owner": map[string]any{"kind": "component", "ref": "box"}, "source": "http",
		"properties": []map[string]any{{"name": "serial-number", "value": "SN-1"}, {"name": "hostname", "value": "box-1"}, {"name": "call-state", "value": "idle"}}})
	if err := r.gw.InsertPropertySamples(r.ctx, storage.FanoutWriter(cloud), []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: box, Key: "mac-address", Value: "02:00:00:00:00:01", Source: "cloud/http"},
		{OwnerKind: "component", OwnerID: box, Key: "serial-number", Value: "SN-1", Source: "cloud/http"},
	}); err != nil {
		t.Fatal(err)
	}
	want := `hostname="box-1" serial-number="SN-1" mac-address="02:00:00:00:00:01"`
	waitFor(t, "the box's own values", func() bool { return r.identity(t, r.owner, "box").line() == want })
	got := r.identity(t, r.owner, "box")
	if o := got.Identity[1].Origin; o == nil || o.Driver != "box-web" || o.ManagedBy != nil {
		t.Errorf("a serial number the box reads itself is its own, whoever else reports it: %+v", o)
	}
	if o := got.Identity[2].Origin; o == nil || o.ManagedBy == nil || o.ManagedBy.ID != cloud {
		t.Errorf("a MAC address names the platform it came through: %+v", o)
	}
	if len(got.Keys) != 1 || got.Keys[0].Key != "call-state" {
		t.Errorf("the stars stay apart: %+v", got.Keys)
	}

	// component:read on the box alone reads the same line, with the platform
	// named and nothing else of it.
	seen := r.identity(t, reader, box)
	if seen.line() != want {
		t.Fatalf("a reader sees %q, want %q", seen.line(), want)
	}
	if o := seen.Identity[2].Origin; o == nil || !o.Restricted || o.ManagedBy == nil || o.ManagedBy.ID != "" || o.Driver != "" {
		t.Errorf("a platform the reader may not open is a name alone: %+v", o)
	}

	// The endpoint says the driver that reads it, to the same reader, so a page
	// needs no list of every endpoint to name it.
	var reach struct {
		Endpoints []struct {
			Driver string `json:"driver"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(r.c.do(reader, http.MethodGet, "/components/"+box+"/reachability", nil, http.StatusOK), &reach); err != nil {
		t.Fatal(err)
	}
	if len(reach.Endpoints) != 1 || reach.Endpoints[0].Driver != "box-web" {
		t.Errorf("the endpoint's driver = %+v, want box-web", reach.Endpoints)
	}

	// Someone typed another serial number: both show.
	if _, err := r.gw.SetProperty(r.ctx, "", "component", "box", "serial-number", "", json.RawMessage(`"SN-TYPED"`), all, all); err != nil {
		t.Fatal(err)
	}
	sn := r.identity(t, r.owner, "box").Identity[1]
	if sn.Value != "SN-TYPED" || sn.Reported != "SN-1" || sn.Origin.Kind != "declared" || sn.ReportedOrigin == nil || sn.ReportedOrigin.Kind != "polled" {
		t.Errorf("a typed serial number beside the reported one: %+v", sn)
	}

	// No driver: what someone typed stands in.
	if _, err := r.gw.SetProperty(r.ctx, "", "component", "bare", "serial-number", "", json.RawMessage(`"SN-9"`), all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetProperty(r.ctx, "", "component", "bare", "ip-address", "", json.RawMessage(`"10.4.12.7"`), all, all); err != nil {
		t.Fatal(err)
	}
	if got := r.identity(t, r.owner, "bare").line(); got != `serial-number="SN-9" ip-address="10.4.12.7"` {
		t.Errorf("a component with no driver = %q, want its serial number and its address", got)
	}
	if _, err := r.gw.SetProperty(r.ctx, "", "component", "bare", "hostname", "", json.RawMessage(`"bare-1"`), all, all); err != nil {
		t.Fatal(err)
	}
	if got := r.identity(t, r.owner, "bare").line(); got != `serial-number="SN-9" hostname="bare-1"` {
		t.Errorf("a component with no driver = %q, want its serial number and its hostname", got)
	}

	// The driver decides, on the next read.
	r.c.do(r.owner, http.MethodPatch, "/drivers/local/box-web", map[string]any{"spec": identitySpec([]string{"call-state"}, []string{"serial-number"})}, http.StatusOK)
	if got := r.identity(t, r.owner, "box").line(); got != `serial-number="SN-TYPED" mac-address="02:00:00:00:00:01"` {
		t.Errorf("after the list changed = %q", got)
	}

	// With its list gone, the driver has the default, and the platform's list
	// still follows it.
	r.c.do(r.owner, http.MethodPatch, "/drivers/local/box-web", map[string]any{"spec": identitySpec([]string{"call-state"}, nil)}, http.StatusOK)
	if got := r.identity(t, r.owner, "box").line(); got != `serial-number="SN-TYPED" hostname="box-1" mac-address="02:00:00:00:00:01"` {
		t.Errorf("with no list = %q", got)
	}
}
