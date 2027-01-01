package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// writeSpy is the real Gateway, counting how often a planned create starts,
// a dry run of one included: a refusal made before the write leaves it at 0.
type writeSpy struct {
	storage.Gateway
	started atomic.Int64
}

func (s *writeSpy) CreatePlan(ctx context.Context, actorID string, plan storage.Plan, sc storage.PlanScopes) (*storage.Planned, error) {
	s.started.Add(1)
	return s.Gateway.CreatePlan(ctx, actorID, plan, sc)
}

func (s *writeSpy) BatchCreatePlannedSystems(ctx context.Context, actorID string, systems []storage.PlannedSystem, sc storage.PlanScopes, validateOnly bool) ([]storage.PlannedSystemResult, error) {
	s.started.Add(1)
	return s.Gateway.BatchCreatePlannedSystems(ctx, actorID, systems, sc, validateOnly)
}

// slotRightsRoles are the parts the callers below are put together from.
var slotRightsRoles = map[string][]string{
	"sr-sys":      {"system:create,read,update", "location:read"},
	"sr-syscr":    {"system:create,read", "location:read"},
	"sr-sysup":    {"system:update"},
	"sr-sysread":  {"system:read", "location:read"},
	"sr-comp":     {"component:create,read,update"},
	"sr-compcr":   {"component:create"},
	"sr-compup":   {"component:update"},
	"sr-noread":   {"system:create,update", "component:create,update", "location:read"},
	"sr-endpoint": {"endpoint:create", "secret:read"},
	"sr-bind":     {"secret:bind"},
}

type slotRights struct {
	*instFixture
	spy  *writeSpy
	base string
	n    int
}

func newSlotRights(t *testing.T) *slotRights {
	t.Helper()
	f := newInstFixture(t)
	// A standard of this test's own, whose one slot takes a display, and a
	// display that attaches over SNMP with a community secret.
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "rights-room", "label": "Rights Room"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/rights-room/slots/screen", map[string]any{
		"label": "Screen", "quorum": 1, "accepted_types": []string{"display"}}, http.StatusOK)
	driver := "snmp-generic"
	if _, err := f.gw.CreateProduct(f.ctx, "", storage.Product{Name: "rights-screen", Label: "Rights Screen", ComponentType: "display", DriverID: &driver}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateSecret(f.ctx, "", storage.SecretSpec{Name: "std-comm", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, scope.Set{All: true}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	for name, perms := range slotRightsRoles {
		if _, err := f.conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
	}
	spy := &writeSpy{Gateway: f.gw}
	srv := httptest.NewServer(api.NewHandler(spy, api.WithLab(true)))
	t.Cleanup(srv.Close)
	return &slotRights{instFixture: f, spy: spy, base: srv.URL}
}

func (f *slotRights) who(grants ...grant) string {
	f.n++
	return userWithGrants(f.t, f.ctx, f.dsn, fmt.Sprintf("slot-rights-%d", f.n), grants)
}

func (f *slotRights) rows() int {
	return f.count(`select (select count(*) from system) + (select count(*) from component) + (select count(*) from endpoint)`)
}

// refused posts body and returns the refusal's detail, failing when the
// status is another one, when anything landed, or when a write was started
// more often than starts.
func (f *slotRights) refused(tok, path string, body any, status int, starts int64) string {
	f.t.Helper()
	before := f.rows()
	f.spy.started.Store(0)
	c := &apiClient{t: f.t, ctx: f.ctx, base: f.base}
	var out struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, path, body, status), &out); err != nil {
		f.t.Fatal(err)
	}
	if n := f.spy.started.Load(); n > starts {
		f.t.Errorf("%s: the write was started %d times before %q, want %d", path, n, out.Detail, starts)
	}
	if n := f.rows(); n != before {
		f.t.Errorf("%s: a refused create left %d rows", path, n-before)
	}
	return out.Detail
}

func everywhere(role string) grant { return grant{role: role, scopeKind: "all"} }

func (f *slotRights) at(role, location string) grant {
	return grant{role: role, scopeKind: "location", scopeID: f.locationID(location)}
}

// roomWithDisplay is a create body at hq with one display chosen, with extra
// fields on top.
func roomWithDisplay(extra map[string]any) map[string]any {
	b := map[string]any{"standard_id": "rights-room", "location": "hq", "system_type_id": "meeting",
		"slots": map[string]any{"screen": map[string]any{"product": "rights-screen"}}}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

func batchOf(rows ...map[string]any) map[string]any { return map[string]any{"requests": rows} }

// TestSlotsCreateRefusesOutOfReachBeforeTheWrite (#3306): a caller who holds
// every permission a create given slots needs, one of them over a place that
// does not cover the new system or its components, is refused before the write
// starts, by a 403 that names the permission. The single create, the batch and
// its dry run all answer the same.
func TestSlotsCreateRefusesOutOfReachBeforeTheWrite(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	attach := map[string]any{"outpost": "edge-1", "slots": map[string]any{"screen": map[string]any{
		"product": "rights-screen", "attach": []map[string]string{{"host": "10.30.0.9", "community": "std-comm"}}}}}
	for _, tc := range []struct {
		name  string
		as    []grant
		extra map[string]any
		names string
	}{
		{"component rights at another location", []grant{everywhere("sr-sys"), f.at("sr-comp", "annex")}, nil, "component:create"},
		{"component create at another location, update everywhere", []grant{everywhere("sr-sys"), f.at("sr-compcr", "annex"), everywhere("sr-compup")}, nil, "component:create"},
		{"endpoint:create at another location", []grant{everywhere("sr-sys"), everywhere("sr-comp"), f.at("sr-endpoint", "annex")}, attach, "endpoint:create"},
	} {
		tok := f.who(tc.as...)
		body := roomWithDisplay(tc.extra)
		dry := batchOf(body)
		dry["validate_only"] = true
		for _, got := range []string{
			f.refused(tok, "/systems", body, http.StatusForbidden, 0),
			f.refused(tok, "/systems:batchCreate", batchOf(body), http.StatusForbidden, 0),
			f.refused(tok, "/systems:batchCreate", dry, http.StatusForbidden, 0),
		} {
			if !strings.Contains(got, "also needs "+tc.names) {
				t.Errorf("%s: refused with %q, want %s named", tc.name, got, tc.names)
			}
		}
	}
}

// TestSlotsCreateRefusesASecretItMayNotBindBeforeTheWrite (#3306): the check
// looks at the reach of secret:bind too, over the secret an attach names.
func TestSlotsCreateRefusesASecretItMayNotBindBeforeTheWrite(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	body := roomWithDisplay(map[string]any{"outpost": "edge-1", "slots": map[string]any{"screen": map[string]any{
		"product": "rights-screen", "attach": []map[string]string{{"host": "10.30.0.6", "community": "std-comm"}}}}})
	tok := f.who(everywhere("sr-sys"), everywhere("sr-comp"), everywhere("sr-endpoint"), f.at("sr-bind", "annex"))
	for path, b := range map[string]any{"/systems": body, "/systems:batchCreate": batchOf(body)} {
		if got := f.refused(tok, path, b, http.StatusForbidden, 0); !strings.Contains(got, "secret:bind") {
			t.Errorf("%s refused with %q, want secret:bind named", path, got)
		}
	}
}

// TestSlotsCreateStillLandsWhereEveryRightReaches (#3306): the check refuses
// no create the write would make. Each caller here could create before it.
func TestSlotsCreateStillLandsWhereEveryRightReaches(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	c := &apiClient{t: t, ctx: f.ctx, base: f.base}
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "wing", "standard_id": "rights-room", "location": "hq"}, http.StatusCreated)
	wing := entityID(t, f.c, f.owner, "/systems", "wing")
	// A system made inside wing takes system:update on wing, which a grant on
	// wing gives, and system:create where the new system lands (#4588).
	over := []grant{{role: "sr-sys", scopeKind: "system", scopeID: wing, scopeOp: "subtree"}, f.at("sr-syscr", "hq"), f.at("sr-sysread", "hq"), everywhere("sr-comp")}
	child := map[string]any{"member_of": "wing"}
	for _, tc := range []struct {
		name  string
		as    []grant
		extra map[string]any
	}{
		// component:create and component:update carry component:read (the
		// read floor), so a role that never spells it out still holds it.
		{"no component:read written in the role", []grant{everywhere("sr-noread")}, nil},
		{"component:create at the location, component:update everywhere", []grant{everywhere("sr-sys"), f.at("sr-compcr", "hq"), everywhere("sr-compup")}, nil},
		// Refused before #4147, for want of an update right over what the
		// create itself makes.
		{"component rights at the location itself", []grant{everywhere("sr-sys"), f.at("sr-comp", "hq")}, nil},
		{"component:update at the location", []grant{everywhere("sr-sys"), everywhere("sr-compcr"), f.at("sr-compup", "hq")}, nil},
		{"system:update at another location", []grant{everywhere("sr-syscr"), f.at("sr-sysup", "annex"), everywhere("sr-comp")}, nil},
		{"deploy at the location", []grant{f.at("deploy", "hq")}, nil},
		{"system rights over the outer system", over, child},
	} {
		t.Log(tc.name)
		tok := f.who(tc.as...)
		c.do(tok, http.MethodPost, "/systems", roomWithDisplay(tc.extra), http.StatusCreated)
		c.do(tok, http.MethodPost, "/systems:batchCreate", batchOf(roomWithDisplay(tc.extra)), http.StatusCreated)
	}
	// A child of a system an earlier request creates is judged where that one lands.
	tok := f.who(append(slices.Clone(over), f.at("sr-sysup", "hq"))...)
	c.do(tok, http.MethodPost, "/systems:batchCreate", batchOf(
		map[string]any{"name": "floor", "standard_id": "rights-room", "member_of": "wing"},
		roomWithDisplay(map[string]any{"member_of": "floor"})), http.StatusCreated)
	// Where a system:update grant reaches no longer matters (#4147), one that
	// names only the parent row included.
	self := f.who(grant{role: "sr-sysup", scopeKind: "system", scopeID: wing, scopeOp: "self"}, everywhere("sr-syscr"), everywhere("sr-comp"))
	c.do(self, http.MethodPost, "/systems", roomWithDisplay(child), http.StatusCreated)
}

// TestSlotsCreateRefusalTellsNothingHidden (#3306): a parent or a location the
// caller may not see answers what one that does not exist answers, word for
// word, even where another of their rights would not reach.
func TestSlotsCreateRefusalTellsNothingHidden(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "hidden", "standard_id": "rights-room", "location": "hq"}, http.StatusCreated)
	// Sees annex alone.
	tok := f.who(f.at("deploy", "annex"))
	for _, path := range []string{"/systems", "/systems:batchCreate"} {
		ask := func(status int, extra map[string]any) string {
			b := roomWithDisplay(extra)
			if path != "/systems" {
				b = batchOf(b)
			}
			return f.refused(tok, path, b, status, 1)
		}
		if a, b := ask(http.StatusNotFound, map[string]any{"location": "annex", "member_of": "hidden"}), ask(http.StatusNotFound, map[string]any{"location": "annex", "member_of": "no-such"}); a != b {
			t.Errorf("%s: a hidden parent answers %q and a missing one %q", path, a, b)
		}
		if a, b := ask(http.StatusUnprocessableEntity, map[string]any{"location": "hq"}), ask(http.StatusUnprocessableEntity, map[string]any{"location": "no-such"}); a != b {
			t.Errorf("%s: a hidden location answers %q and a missing one %q", path, a, b)
		}
	}
}

// TestSlotsBatchRefusesAtItsFirstRow (#3306): the check keeps the batch's
// order. An earlier row the write would refuse is the one named, and a row no
// right reaches is named at its own position, a child of an earlier row too.
func TestSlotsBatchRefusesAtItsFirstRow(t *testing.T) {
	t.Parallel()
	f := newSlotRights(t)
	tok := f.who(everywhere("sr-sys"), f.at("sr-comp", "annex"))
	plain := map[string]any{"name": "plain", "standard_id": "rights-room", "location": "hq"}
	noType := map[string]any{"name": "plain", "standard_id": "rights-room", "location": "hq", "system_type_id": "no-such-type"}
	if got := f.refused(tok, "/systems:batchCreate", batchOf(plain, roomWithDisplay(nil)), http.StatusForbidden, 1); !strings.HasPrefix(got, "requests[1]: ") || !strings.Contains(got, "component:create") {
		t.Errorf("a row out of reach answers %q, want requests[1] and component:create", got)
	}
	if got := f.refused(tok, "/systems:batchCreate", batchOf(plain, roomWithDisplay(map[string]any{"member_of": "plain"})), http.StatusForbidden, 1); !strings.HasPrefix(got, "requests[1]: ") || !strings.Contains(got, "component:create") {
		t.Errorf("a child of an earlier row out of reach answers %q, want requests[1] and component:create", got)
	}
	if got := f.refused(tok, "/systems:batchCreate", batchOf(noType, roomWithDisplay(nil)), http.StatusUnprocessableEntity, 1); !strings.HasPrefix(got, "requests[0]: ") {
		t.Errorf("an earlier refused row answers %q, want requests[0]", got)
	}
}
