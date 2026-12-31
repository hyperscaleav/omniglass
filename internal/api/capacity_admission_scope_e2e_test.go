package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Admission and scope (#3433): a person who may only write at one location is
// refused for scope before any capacity check, and, without a fleet-wide
// platform:read, sees no figure about the whole install in a warning or a
// plan-limit refusal. With a fleet-wide platform:read the figures are there.

// scopedAdmission is an admission rig with two locations, hq and annex, and
// two people who may build at hq only: located, who holds deploy at hq and
// nothing else, and reader, who holds the same and a fleet-wide grant of a
// role carrying platform:read alone, so it reads the platform (GET
// /platform/capacity) across the install. The viewer floor does not carry
// platform:read: a bare wildcard never names the platform.
type scopedAdmission struct {
	*admissionRig
	located, reader string
}

func newScopedAdmission(t *testing.T, opts ...api.Option) *scopedAdmission {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := seededDSN(t)
	// The handler reads roles when it is built, so the role goes in first.
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(context.Background(), `insert into role (name, official, permissions, inherits) values ('platform-reader', false, '{platform:read}', '{}')`); err != nil {
		t.Fatalf("insert role: %v", err)
	}
	_ = conn.Close(context.Background())
	r := newAdmissionRigOn(t, dsn, opts...)
	var hq struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated), &hq); err != nil || hq.ID == "" {
		t.Fatalf("create hq: %v", err)
	}
	r.c.do(r.owner, http.MethodPost, "/locations", map[string]any{"name": "annex", "location_type": "campus"}, http.StatusCreated)
	at := grant{role: "deploy", scopeKind: "location", scopeID: hq.ID}
	return &scopedAdmission{
		admissionRig: r,
		located:      userWithGrants(t, r.ctx, r.dsn, "hq-builder", []grant{at}),
		reader:       userWithGrants(t, r.ctx, r.dsn, "hq-builder-reads-platform", []grant{at, {role: "platform-reader", scopeKind: "all"}}),
	}
}

// systemsHeld is how many systems the install holds now.
func (r *admissionRig) systemsHeld(t *testing.T) int {
	t.Helper()
	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, n := range in.SystemsByType {
		held += n
	}
	return held
}

// refusalWire is a plan-limit refusal with each figure kept as raw JSON, so a
// test can tell a figure left out from a figure of zero.
type refusalWire struct {
	Type      string          `json:"type"`
	Detail    string          `json:"detail"`
	Limit     string          `json:"limit"`
	Queue     string          `json:"queue"`
	Ceiling   json.RawMessage `json:"ceiling"`
	Projected json.RawMessage `json:"projected"`
}

// rawWarnings is the capacity_warnings of a response, each kept as its raw
// fields.
func rawWarnings(t *testing.T, b []byte) []map[string]json.RawMessage {
	t.Helper()
	return decode[struct {
		Warnings []map[string]json.RawMessage `json:"capacity_warnings"`
	}](t, b).Warnings
}

// assertBare fails unless every warning names its queue and carries no figure.
func assertBare(t *testing.T, what string, ws []map[string]json.RawMessage) {
	t.Helper()
	if len(ws) == 0 {
		t.Fatalf("%s: no capacity_warnings, want a bare one", what)
	}
	for _, w := range ws {
		if len(w["queue"]) == 0 {
			t.Errorf("%s: warning %v names no queue", what, w)
		}
		for _, f := range []string{"utilization_before", "utilization_after"} {
			if _, ok := w[f]; ok {
				t.Errorf("%s: warning carries %s for a caller without a fleet-wide platform:read: %v", what, f, w)
			}
		}
	}
}

// assertFigured fails unless every warning carries both figures.
func assertFigured(t *testing.T, what string, ws []map[string]json.RawMessage) {
	t.Helper()
	if len(ws) == 0 {
		t.Fatalf("%s: no capacity_warnings", what)
	}
	for _, w := range ws {
		for _, f := range []string{"utilization_before", "utilization_after"} {
			if _, ok := w[f]; !ok {
				t.Errorf("%s: warning has no %s for a caller with a fleet-wide platform:read: %v", what, f, w)
			}
		}
	}
}

// assertBareRefusal fails unless b is a plan-limit refusal with no install
// figure: no ceiling, no projected count, and no number of systems in the
// detail.
func assertBareRefusal(t *testing.T, what string, b []byte) {
	t.Helper()
	p := decode[refusalWire](t, b)
	if !strings.HasSuffix(p.Type, "plan-limit-exceeded") || p.Limit == "" {
		t.Fatalf("%s: not a plan-limit refusal: %s", what, b)
	}
	if p.Ceiling != nil || p.Projected != nil {
		t.Errorf("%s: refusal carries install figures for a caller without a fleet-wide platform:read: %s", what, b)
	}
	if strings.ContainsAny(p.Detail, "0123456789") {
		t.Errorf("%s: refusal detail names an install figure: %q", what, p.Detail)
	}
}

// TestAdmissionScopeRefusesBeforeThePlanLimit: a system create the caller may
// not make is refused for scope, not for the plan limit; one it may make past
// the limit is refused with no install figure in the body.
func TestAdmissionScopeRefusesBeforeThePlanLimit(t *testing.T) {
	t.Parallel()
	r := newScopedAdmission(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	r.create(t, "already-here", http.StatusCreated) // a plan limit counts at least one system
	held := r.systemsHeld(t)
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_systems": held}}, http.StatusOK)

	// A root with no location needs a fleet-wide grant: a 403, not the limit.
	r.c.do(r.located, http.MethodPost, "/systems", map[string]any{"name": "rootless"}, http.StatusForbidden)
	// A location the caller cannot read is refused as a missing one is.
	r.c.do(r.located, http.MethodPost, "/systems", map[string]any{"name": "at-annex", "location": "annex"}, http.StatusUnprocessableEntity)
	// The batch create holds each request to the same scope.
	r.c.do(r.located, http.MethodPost, "/systems:batchCreate", map[string]any{"requests": []map[string]any{{"name": "batched-root"}}}, http.StatusForbidden)

	// Inside the scope, past the limit: refused, with nothing about the install.
	assertBareRefusal(t, "create at hq", r.c.do(r.located, http.MethodPost, "/systems", map[string]any{"name": "at-hq", "location": "hq"}, http.StatusConflict))
	assertBareRefusal(t, "batch create at hq", r.c.do(r.located, http.MethodPost, "/systems:batchCreate",
		map[string]any{"requests": []map[string]any{{"name": "batched-hq", "location": "hq"}}}, http.StatusConflict))
	r.c.do(r.owner, http.MethodGet, "/systems/at-hq", nil, http.StatusNotFound)

	// A caller who reads the platform fleet-wide gets the figures, as before.
	p := decode[refusalWire](t, r.c.do(r.reader, http.MethodPost, "/systems", map[string]any{"name": "at-hq", "location": "hq"}, http.StatusConflict))
	if p.Limit != "max_systems" || string(p.Ceiling) != strconv.Itoa(held) || string(p.Projected) != strconv.Itoa(held+1) {
		t.Errorf("refusal for a platform reader = %+v, want max_systems with ceiling %d and projected %d", p, held, held+1)
	}
}

// TestAdmissionWarningsCarryFiguresOnlyForAPlatformReader: with no limit a
// create inside the caller's scope lands and warns, naming the queue alone
// unless the caller reads the platform fleet-wide.
func TestAdmissionWarningsCarryFiguresOnlyForAPlatformReader(t *testing.T) {
	t.Parallel()
	r := newScopedAdmission(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	assertBare(t, "create at hq", rawWarnings(t, r.c.do(r.located, http.MethodPost, "/systems", map[string]any{"name": "bare-hq", "location": "hq"}, http.StatusCreated)))
	assertBare(t, "batch create at hq", rawWarnings(t, r.c.do(r.located, http.MethodPost, "/systems:batchCreate",
		map[string]any{"requests": []map[string]any{{"name": "bare-batched", "location": "hq"}}}, http.StatusCreated)))
	assertFigured(t, "create by a platform reader", rawWarnings(t, r.c.do(r.reader, http.MethodPost, "/systems", map[string]any{"name": "full-hq", "location": "hq"}, http.StatusCreated)))
}

// TestAdmissionStandardBindScopeFirst: binding a standard to a system the
// caller may read but not update is refused for scope (403), not for the plan
// limit; the owner, who may, is refused for the limit.
func TestAdmissionStandardBindScopeFirst(t *testing.T) {
	t.Parallel()
	dep := calibratedDeployment()
	dep.CalcRulesPerSystem = 1
	costs := calibratedCosts()
	costs.Operations[0].Millicores, costs.Operations[0].WallMs = 30000, 30000
	r := newScopedAdmission(t, api.WithCapacityCosts(costs), api.WithCapacityDeployment(dep))
	r.c.do(r.owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/standards", map[string]any{"name": "busy", "label": "Busy"}, http.StatusCreated)
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "busy", storage.SystemSlotSpec{Name: "left", Label: "left", Quorum: new(0)}); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "temp-mean",
		"inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}}, "reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules/local/temp-mean/bindings", map[string]any{"standard": "busy"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": "room-1", "location": "hq"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"calc_tick": 0.5}}}, http.StatusOK)

	// Deploy at one location, beside a role that reads the whole fleet, reads the
	// systems at another and does not update them.
	elsewhere := userWithGrants(t, r.ctx, r.dsn, "annex-builder", []grant{{role: "viewer", scopeKind: "all"},
		{role: "deploy", scopeKind: "location", scopeID: entityID(t, r.c, r.owner, "/locations", "annex")}})
	r.c.do(elsewhere, http.MethodPatch, "/systems/room-1", map[string]any{"standard_id": "busy"}, http.StatusForbidden)
	p := decode[refusalWire](t, r.c.do(r.owner, http.MethodPatch, "/systems/room-1", map[string]any{"standard_id": "busy"}, http.StatusConflict))
	if p.Queue != "calc_tick" || p.Ceiling == nil || p.Projected == nil {
		t.Errorf("owner's refusal = %+v, want calc_tick with its figures", p)
	}
}

// TestAdmissionDriverAttachScopeFirst: an attach to a component outside the
// caller's scope is refused for scope (422, as a missing component), not for
// the plan limit; one inside it is refused for the limit with no figure, and
// warns with no figure when there is no limit.
func TestAdmissionDriverAttachScopeFirst(t *testing.T) {
	t.Parallel()
	r := newScopedAdmission(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	var spec map[string]any
	if err := jsonUnmarshal([]byte(portTableDriver), &spec); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/drivers", map[string]any{"name": "port-table", "label": "Port table", "spec": spec}, http.StatusCreated)
	all := scope.Set{All: true}
	for name, loc := range map[string]string{"sw-hq": "hq", "sw-hq-2": "hq", "sw-annex": "annex"} {
		l := loc
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, LocationName: &l}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(tok, comp string, want int) []byte {
		return r.c.do(tok, http.MethodPost, "/endpoints", map[string]any{"driver": "port-table", "component": comp, "inputs": map[string]string{"host": "10.0.0.1"}}, want)
	}
	assertBare(t, "attach at hq", rawWarnings(t, attach(r.located, "sw-hq", http.StatusCreated)))

	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": 0.5}}}, http.StatusOK)
	attach(r.located, "sw-annex", http.StatusUnprocessableEntity)
	assertBareRefusal(t, "attach at hq", attach(r.located, "sw-hq-2", http.StatusConflict))
	p := decode[refusalWire](t, attach(r.reader, "sw-hq-2", http.StatusConflict))
	if p.Queue != "ingest" || p.Ceiling == nil || p.Projected == nil {
		t.Errorf("platform reader's refusal = %+v, want ingest with its figures", p)
	}
}
