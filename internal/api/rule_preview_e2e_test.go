package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type previewOut struct {
	Owners []struct {
		Owner   string `json:"owner"`
		OwnerID string `json:"owner_id"`
		Judged  bool   `json:"evaluated"`
		InForce []struct {
			Instance string     `json:"instance"`
			Since    *time.Time `json:"since"`
		} `json:"in_force"`
		Transitions []struct {
			Instance string    `json:"instance"`
			At       time.Time `json:"at"`
			Kind     string    `json:"kind"`
		} `json:"transitions"`
		StateUnknown []struct {
			Instance string `json:"instance"`
		} `json:"state_unknown"`
	} `json:"owners"`
	OwnersJudged int  `json:"owners_judged"`
	OwnersTotal  int  `json:"owners_total"`
	OwnerCap     int  `json:"owner_cap"`
	Truncated    bool `json:"truncated"`
}

type previewSeries struct {
	component, kind string
	since           *time.Time
}

// transitions, inForce and unknown flatten the owners' rows, owner by owner.
func (p previewOut) transitions() []previewSeries {
	var out []previewSeries
	for _, o := range p.Owners {
		for _, e := range o.Transitions {
			out = append(out, previewSeries{component: o.Owner, kind: e.Kind})
		}
	}
	return out
}

func (p previewOut) inForce() []previewSeries {
	var out []previewSeries
	for _, o := range p.Owners {
		for _, s := range o.InForce {
			out = append(out, previewSeries{component: o.Owner, since: s.Since})
		}
	}
	return out
}

func (p previewOut) unknown() int {
	n := 0
	for _, o := range p.Owners {
		n += len(o.StateUnknown)
	}
	return n
}

// TestPreviewEventRuleAPI drives POST /event-rules:preview (#959): a
// candidate rule's transitions over the last 24h and the series it holds in force
// now, evaluated within the caller's component read scope, sustains not taken
// (refused), writing nothing. Gated by rule:read; a bad criterion is a 422
// at its position.
func TestPreviewEventRuleAPI(t *testing.T) {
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
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	all := scope.Set{All: true}
	for _, name := range []string{"pa-1", "pa-2"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, s := range []struct {
		comp, value string
		ago         time.Duration
	}{{"pa-1", "down", 3 * time.Hour}, {"pa-1", "up", 2 * time.Hour}, {"pa-2", "down", time.Hour}} {
		if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: s.comp,
			Key: "endpoint-reachable", Instance: "tcp", Value: s.value, TS: now.Add(-s.ago)}}); err != nil {
			t.Fatal(err)
		}
	}
	viewer := setupAllViewer(t, ctx, dsn, "preview-viewer")
	pa1, err := gw.GetComponent(ctx, "pa-1", all)
	if err != nil {
		t.Fatal(err)
	}
	compViewer := setupScopedUser(t, ctx, dsn, "pa1-viewer", grantSpec{role: "viewer", scopeKind: "component", scopeID: pa1.ID})
	south := c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "south", "location_type": "campus"}, http.StatusCreated)
	var loc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(south, &loc); err != nil {
		t.Fatal(err)
	}
	placeViewer := setupScopedUser(t, ctx, dsn, "south-viewer", grantSpec{role: "viewer", scopeKind: "location", scopeID: loc.ID})
	limited := setupLimitedUser(t, ctx, dsn)

	body := map[string]any{"sample_key": "endpoint-reachable", "fire_criteria": map[string]any{"expr": `value == "down"`}}
	// A preview evaluates each sample alone, so its body takes no sustain: one
	// is refused as any field the body does not take is (#3333).
	c.do(viewer, http.MethodPost, "/event-rules:preview", map[string]any{"sample_key": "endpoint-reachable",
		"fire_criteria": map[string]any{"expr": `value == "down"`}, "fire_sustain": "15s"}, http.StatusUnprocessableEntity)
	preview := func(tok string, b map[string]any) previewOut {
		t.Helper()
		var out previewOut
		if err := json.Unmarshal(c.do(tok, http.MethodPost, "/event-rules:preview", b, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := preview(viewer, body)
	if got.Truncated || got.OwnerCap != storage.RulePreviewOwnerCap || got.OwnersJudged != 2 || got.OwnersTotal != 2 || got.unknown() != 2 {
		t.Fatalf("bounds %+v", got)
	}
	// Neither series has a deciding sample before the window, so each starts
	// unknown: pa-1's down sets its state and its up is a clear transition; pa-2's
	// down sets it in force, with no transition to say since when.
	if e := got.transitions(); len(e) != 1 || e[0].component != "pa-1" || e[0].kind != "clear" {
		t.Fatalf("transitions %+v, want pa-1's clear", e)
	}
	if f := got.inForce(); len(f) != 1 || f[0].component != "pa-2" || f[0].since != nil {
		t.Fatalf("in force now %+v, want pa-2 with no since", f)
	}
	// At a point it judges that component alone (#3329).
	if one := preview(viewer, map[string]any{"sample_key": "endpoint-reachable", "fire_criteria": map[string]any{"expr": `value == "down"`},
		"component": "pa-2"}); len(one.Owners) != 1 || one.Owners[0].Owner != "pa-2" {
		t.Fatalf("at pa-2 the preview reads %+v", one)
	}

	// The caller's component read scope fences the preview: watching every
	// component, a viewer of pa-1 previews pa-1 alone, and a viewer of an
	// empty place previews nothing.
	everyone := map[string]any{"sample_key": "endpoint-reachable", "fire_criteria": map[string]any{"expr": `value == "down"`}}
	if mine := preview(compViewer, everyone); len(mine.transitions()) != 1 || mine.transitions()[0].component != "pa-1" || len(mine.inForce()) != 0 {
		t.Fatalf("a viewer of pa-1 sees %+v, want only pa-1's clear", mine)
	}
	if none := preview(placeViewer, everyone); len(none.Owners) != 0 || none.OwnersTotal != 0 {
		t.Fatalf("a viewer of an empty place sees %+v, want nothing", none)
	}
	// Naming a component the caller cannot read is the same 422 as naming
	// one that does not exist: the preview does not say it is there.
	named := func(comp string) []byte {
		return c.do(compViewer, http.MethodPost, "/event-rules:preview", map[string]any{"sample_key": "endpoint-reachable",
			"fire_criteria": map[string]any{"expr": `value == "down"`}, "component": comp},
			http.StatusUnprocessableEntity)
	}
	hidden, missing := named("pa-2"), named("no-such-component")
	if strings.ReplaceAll(string(hidden), "pa-2", "X") != strings.ReplaceAll(string(missing), "no-such-component", "X") {
		t.Fatalf("an out-of-scope name answers %s, a missing one %s: they must read the same", hidden, missing)
	}

	// A bad criterion is a 422 at its position; rule:read gates it.
	var p struct {
		Errors []struct {
			Location string         `json:"location"`
			Value    map[string]any `json:"value"`
		} `json:"errors"`
	}
	bad := map[string]any{"sample_key": "endpoint-reachable", "fire_criteria": map[string]any{"expr": "value ==\n  nope"}}
	if err := json.Unmarshal(c.do(viewer, http.MethodPost, "/event-rules:preview", bad, http.StatusUnprocessableEntity), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Errors) != 1 || p.Errors[0].Location != "body.fire_criteria.expr" || p.Errors[0].Value["line"] != 2.0 {
		t.Fatalf("a bad criterion's 422 %+v, want body.fire_criteria.expr at line 2", p.Errors)
	}
	c.do(limited, http.MethodPost, "/event-rules:preview", body, http.StatusForbidden)
}
