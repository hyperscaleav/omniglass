package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

// TestADeployLocationGrantCommissionsTheDevicesPlacedInIt is #2687: the field
// tech devseed ships as tech-east (the deploy role at a location, under only)
// places a device and attaches the endpoint that makes it collect, then reads
// that endpoint back. Before #2687 the role carried no endpoint:create, and an
// endpoint's scope stayed on the component tier, so no location grant of any
// role reached one: a location-scoped operator, who holds endpoint:create, was
// refused the same attach.
//
// The reach is a location grant's create-and-read half (ADR-1498, widened by
// ADR-2687): editing an endpoint keeps its own tier until the rest of #10, a
// component outside the grant is as absent as it is to the component routes,
// and a self location grant still reaches nothing placed in its location.
func TestADeployLocationGrantCommissionsTheDevicesPlacedInIt(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)
	ctx := context.Background()
	icmp := func(component string) map[string]any {
		return map[string]any{"component": component, "transport": "icmp", "params": map[string]any{"target": "127.0.0.1"}}
	}
	endpointsOf := func(tok string) []string {
		t.Helper()
		var env struct {
			Endpoints []struct {
				Component string `json:"component"`
			} `json:"endpoints"`
		}
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/endpoints", nil, http.StatusOK), &env); err != nil {
			t.Fatalf("decode endpoints: %v", err)
		}
		out := []string{}
		for _, e := range env.Endpoints {
			out = append(out, e.Component)
		}
		slices.Sort(out)
		return out
	}

	// The tech places a device in its location and attaches its endpoint.
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "lectern-pc", "product": "generic-device", "location": "annex",
	}, http.StatusCreated)
	lectern := createdID(t, f.c.do(f.techEast, http.MethodPost, "/endpoints", icmp("lectern-pc"), http.StatusCreated))
	// A device placed there by someone else, and one placed by its primary
	// system alone, are the tech's to commission too.
	f.c.do(f.techEast, http.MethodPost, "/endpoints", icmp("rack"), http.StatusCreated)
	f.c.do(f.techEast, http.MethodPost, "/endpoints", icmp("amp"), http.StatusCreated)

	// It reads back exactly what it commissioned, and nothing in west.
	f.c.do(f.owner, http.MethodPost, "/endpoints", icmp("rack-west"), http.StatusCreated)
	if got, want := endpointsOf(f.techEast), []string{"amp", "lectern-pc", "rack"}; !slices.Equal(got, want) {
		t.Errorf("tech-east lists the endpoints of %v, want %v", got, want)
	}
	f.c.do(f.techEast, http.MethodGet, "/endpoints/"+lectern, nil, http.StatusOK)

	// A device outside the grant is refused, and nothing is written. (Which
	// refusal it is, against a device that does not exist, is the create's
	// parent-disclosure question, #1964, not this reach's.)
	if status, body := f.c.send(f.techEast, http.MethodPost, "/endpoints", icmp("rack-west")); status == http.StatusCreated {
		t.Errorf("tech-east attached an endpoint outside its grant: %s", body)
	}
	if got, want := endpointsOf(f.owner), []string{"amp", "lectern-pc", "rack", "rack-west"}; !slices.Equal(got, want) {
		t.Errorf("the fleet holds the endpoints of %v, want %v", got, want)
	}

	// Editing the endpoint keeps its own tier (#10): readable, so the truthful 403.
	f.c.do(f.techEast, http.MethodPatch, "/endpoints/"+lectern, map[string]any{"label": "Lectern"}, http.StatusForbidden)
	f.c.do(f.owner, http.MethodPatch, "/endpoints/"+lectern, map[string]any{"label": "Lectern"}, http.StatusOK)

	// The same reach serves a location-scoped operator, which always held
	// endpoint:create and was refused it at a location all the same.
	eastID := entityID(t, f.c, f.owner, "/locations", "east")
	op := userWithGrants(t, ctx, f.dsn, "operator-east", []grant{{role: "operator", scopeKind: "location", scopeID: eastID}})
	f.c.do(op, http.MethodPost, "/components", map[string]any{
		"name": "podium-mic", "product": "generic-device", "location": "annex",
	}, http.StatusCreated)
	f.c.do(op, http.MethodPost, "/endpoints", icmp("podium-mic"), http.StatusCreated)

	// A self location grant grows nothing under its node on any tier.
	annexID := entityID(t, f.c, f.owner, "/locations", "annex")
	self := userWithGrants(t, ctx, f.dsn, "operator-annex-self", []grant{{role: "operator", scopeKind: "location", scopeID: annexID, scopeOp: "self"}})
	if status, body := f.c.send(self, http.MethodPost, "/endpoints", icmp("rack")); status == http.StatusCreated {
		t.Errorf("a self location grant attached an endpoint: %s", body)
	}
	if got := endpointsOf(self); len(got) != 0 {
		t.Errorf("a self location grant lists the endpoints of %v, want none", got)
	}

	// Granted on the device itself, deploy commissions and edits its endpoint.
	panel := createdID(t, f.c.do(f.owner, http.MethodPost, "/components", map[string]any{
		"name": "panel", "product": "generic-device", "location": "west",
	}, http.StatusCreated))
	tech := userWithGrants(t, ctx, f.dsn, "tech-panel", []grant{{role: "deploy", scopeKind: "component", scopeID: panel}})
	panelEP := createdID(t, f.c.do(tech, http.MethodPost, "/endpoints", icmp("panel"), http.StatusCreated))
	f.c.do(tech, http.MethodPatch, "/endpoints/"+panelEP, map[string]any{"label": "Panel"}, http.StatusOK)
}
