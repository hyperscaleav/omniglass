package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type impairmentBody struct {
	Unplugged bool    `json:"unplugged"`
	LatencyMs int     `json:"latency_ms"`
	JitterMs  int     `json:"jitter_ms"`
	LossPct   float64 `json:"loss_pct"`
	RateKbit  int     `json:"rate_kbit"`
}

// TestComponentImpairmentAPI drives GET/PUT /components/{name}/impairment:
// an operator breaks and repairs a simulated device, a viewer can look but
// not break, a value the network cannot apply is a 422, and the outpost's
// simulation view shows the device impaired.
func TestComponentImpairmentAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "dsp"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, outpost := "dsp", "edge"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp, Outpost: &outpost,
		Params: []byte(`{"target":"127.60.0.5:1710"}`)}, all); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	var got impairmentBody
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/dsp/impairment", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if got != (impairmentBody{}) {
		t.Fatalf("a fresh device reads %+v, want healthy", got)
	}
	c.do(ownerTok, http.MethodPut, "/components/dsp/impairment", map[string]any{"unplugged": true}, http.StatusOK)
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/dsp/impairment", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Unplugged {
		t.Fatalf("after unplugging: %+v", got)
	}
	var view struct {
		Devices []struct {
			Impairment *impairmentBody `json:"impairment"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/outposts/edge/simulation", nil, http.StatusOK), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Devices) != 1 || view.Devices[0].Impairment == nil || !view.Devices[0].Impairment.Unplugged {
		t.Fatalf("simulation view = %+v, want the device shown unplugged", view)
	}

	c.do(ownerTok, http.MethodPut, "/components/dsp/impairment", map[string]any{"latency_ms": 10, "jitter_ms": 50}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPut, "/components/dsp/impairment", map[string]any{"rate_kbit": 3_000_000_000}, http.StatusUnprocessableEntity)

	viewer := setupAllViewer(t, ctx, dsn, "impair-viewer")
	c.do(viewer, http.MethodGet, "/components/dsp/impairment", nil, http.StatusOK)
	c.do(viewer, http.MethodPut, "/components/dsp/impairment", map[string]any{}, http.StatusForbidden)
	c.do(ownerTok, http.MethodGet, "/components/ghost/impairment", nil, http.StatusNotFound)

	// An all-zero body is a healthy device: replugged.
	c.do(ownerTok, http.MethodPut, "/components/dsp/impairment", map[string]any{}, http.StatusOK)
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/dsp/impairment", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if got != (impairmentBody{}) {
		t.Fatalf("after replugging: %+v", got)
	}
}

// TestComponentDeviceFaultsAPI (#3175): an operator plants named faults inside
// a simulated projector through the impairment, by its family's names; the
// simulation view offers the faults its family declares; a fault the family
// does not declare, or an input the fault does not offer, is a 422 naming what
// it offers; and an empty body clears them.
func TestComponentDeviceFaultsAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	product := "boreal-beam-340"
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "projector", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, outpost := "projector", "edge"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp, Outpost: &outpost,
		Params: []byte(`{"target":"127.60.0.6:161"}`)}, all); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	type fault struct {
		Name  string `json:"name"`
		Input string `json:"input,omitempty"`
	}
	type body struct {
		Unplugged bool    `json:"unplugged"`
		Faults    []fault `json:"faults"`
	}
	var got body
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPut, "/components/projector/impairment",
		map[string]any{"faults": []fault{{Name: "no-sync", Input: "hdmi2"}, {Name: "lamp-near-end"}}}, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Faults) != 2 || got.Faults[0].Name != "lamp-near-end" || got.Faults[1] != (fault{Name: "no-sync", Input: "hdmi2"}) {
		t.Fatalf("stored faults = %+v, want lamp-near-end and no-sync on hdmi2", got.Faults)
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/projector/impairment", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Faults) != 2 {
		t.Fatalf("read back %+v", got)
	}
	var view struct {
		Devices []struct {
			Impairment   *body `json:"impairment"`
			FaultChoices []struct {
				Name    string   `json:"name"`
				Summary string   `json:"summary"`
				Inputs  []string `json:"inputs"`
			} `json:"fault_choices"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/outposts/edge/simulation", nil, http.StatusOK), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Devices) != 1 || view.Devices[0].Impairment == nil || len(view.Devices[0].Impairment.Faults) != 2 {
		t.Fatalf("simulation view = %+v, want the device shown with its faults", view)
	}
	choices := map[string][]string{}
	for _, f := range view.Devices[0].FaultChoices {
		if f.Summary == "" {
			t.Errorf("fault %s offered with no summary", f.Name)
		}
		choices[f.Name] = f.Inputs
	}
	if _, ok := choices["filter-due"]; !ok || len(choices["no-sync"]) != 2 {
		t.Fatalf("fault choices = %+v, want the projector's three, no-sync on two inputs", choices)
	}

	if b := string(c.do(ownerTok, http.MethodPut, "/components/projector/impairment",
		map[string]any{"faults": []fault{{Name: "fan-stuck"}}}, http.StatusUnprocessableEntity)); !strings.Contains(b, "lamp-near-end") {
		t.Errorf("an unknown fault's 422 = %s, want it to name what the projector offers", b)
	}
	c.do(ownerTok, http.MethodPut, "/components/projector/impairment", map[string]any{"faults": []fault{{Name: "no-sync", Input: "dp1"}}}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPut, "/components/projector/impairment", map[string]any{"faults": []fault{{Name: "filter-due", Input: "hdmi1"}}}, http.StatusUnprocessableEntity)

	c.do(ownerTok, http.MethodPut, "/components/projector/impairment", map[string]any{}, http.StatusOK)
	got = body{}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/projector/impairment", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Faults) != 0 {
		t.Fatalf("cleared, it still reads %+v", got.Faults)
	}
}
