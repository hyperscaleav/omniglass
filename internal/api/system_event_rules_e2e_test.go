package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestSystemEventRuleAPI drives the system event rule catalog and every
// binding route as each kind of caller (#3253): the catalog is written under
// rule:* with an all-scope grant and read at rule:read; binding to a system
// takes system:update over it (a deployer scoped to one room binds there and
// nowhere else), to a standard standard:update with an all-scope grant; a
// binding that does not fit is a 422 naming the slot, a duplicate a 409; the
// effective reads name each field's source; every binding write is audited.
func TestSystemEventRuleAPI(t *testing.T) {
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
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "ser-std"}); err != nil {
		t.Fatal(err)
	}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "ser-bare"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "ser-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "ser-std"
	var roomA string
	for _, name := range []string{"ser-room-a", "ser-room-b"} {
		s, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name, StandardID: &std}, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if roomA == "" {
			roomA = s.ID
		}
	}
	viewer := setupAllViewer(t, ctx, dsn, "ser-viewer")
	deployer := setupScopedUser(t, ctx, dsn, "ser-deployer", grantSpec{role: "deploy", scopeKind: "system", scopeID: roomA})
	scopedAdmin := setupScopedUser(t, ctx, dsn, "ser-admin", grantSpec{role: "admin", scopeKind: "system", scopeID: roomA})

	// The catalog: rule:create with an all-scope grant; a viewer reads it.
	rule := map[string]any{"name": "ser-dark", "label": "Dark", "fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "absent"`},
		"fire_sustain": "30s", "severity": "high", "fire_event_type": "rule-fired", "clear_event_type": "rule-cleared"}
	c.do(viewer, http.MethodPost, "/system-event-rules", rule, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPost, "/system-event-rules", rule, http.StatusForbidden)
	var created struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Namespace string   `json:"namespace"`
		Slots     []string `json:"slots"`
		Severity  string   `json:"severity"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/system-event-rules", rule, http.StatusCreated), &created); err != nil {
		t.Fatal(err)
	}
	if created.Namespace != "local" || strings.Join(created.Slots, ",") != "projection" || created.Severity != "high" {
		t.Fatalf("created %+v", created)
	}
	c.do(ownerTok, http.MethodPost, "/system-event-rules", rule, http.StatusConflict)
	// Its live state rides the row as a component event rule's does (#3329):
	// clear while it holds nothing.
	var listed struct {
		Rules []map[string]any `json:"system_event_rules"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/system-event-rules", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/system-event-rules/local/ser-dark", nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	for _, r := range append(listed.Rules, got) {
		if r["name"] != "ser-dark" {
			continue
		}
		for _, k := range []string{"firing", "open_alarms", "pending_streaks"} {
			if v, ok := r[k].(float64); !ok || v != 0 {
				t.Fatalf("%s = %v, want 0 on a rule holding nothing", k, r[k])
			}
		}
	}
	c.do(viewer, http.MethodPatch, "/system-event-rules/local/ser-dark", map[string]any{"label": "x"}, http.StatusForbidden)
	const bindings = "/system-event-rules/local/ser-dark/bindings"

	// A system binding is scoped: the deployer binds its own room and cannot
	// reach another; a standard binding takes standard:update and an
	// all-scope grant.
	c.do(viewer, http.MethodPost, bindings, map[string]any{"system": "ser-room-a"}, http.StatusForbidden)
	c.do(deployer, http.MethodPost, bindings, map[string]any{"standard": "ser-std"}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPost, bindings, map[string]any{"standard": "ser-std"}, http.StatusForbidden)
	var made struct {
		Point     string `json:"point"`
		Address   string `json:"address"`
		Overrides struct {
			Severity *string `json:"severity"`
		} `json:"overrides"`
	}
	if err := json.Unmarshal(c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "ser-room-a", "severity": "warning"},
		http.StatusCreated), &made); err != nil {
		t.Fatal(err)
	}
	if made.Point != "system" || made.Address != "system:ser-room-a" || made.Overrides.Severity == nil || *made.Overrides.Severity != "warning" {
		t.Fatalf("made %+v", made)
	}
	c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "ser-room-b"}, http.StatusUnprocessableEntity)
	c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "ser-room-a"}, http.StatusConflict)
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"standard": "ser-std"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"standard": "ser-std", "system": "ser-room-b"}, http.StatusUnprocessableEntity)
	if body := c.do(ownerTok, http.MethodPost, bindings, map[string]any{"standard": "ser-bare"},
		http.StatusUnprocessableEntity); !strings.Contains(string(body), "projection") {
		t.Errorf("an unfit binding's refusal does not name the slot: %s", body)
	}

	// Every rule:read holder lists the bindings; a system binding only on a
	// system the caller reads.
	var list struct {
		Bindings []json.RawMessage `json:"bindings"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, bindings, nil, http.StatusOK), &list); err != nil || len(list.Bindings) != 2 {
		t.Fatalf("the viewer lists %d bindings (%v), want the standard's and the system's", len(list.Bindings), err)
	}

	// An override: null inherits again; the point's permission gates it.
	c.do(deployer, http.MethodPatch, bindings+"/standard:ser-std", map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPatch, bindings+"/standard:ser-std", map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodDelete, bindings+"/standard:ser-std", nil, http.StatusForbidden)
	c.do(deployer, http.MethodPatch, bindings+"/system:ser-room-a", map[string]any{"severity": nil, "fire_sustain": "5s"}, http.StatusOK)
	c.do(deployer, http.MethodPatch, bindings+"/system:ser-room-a", map[string]any{"fire_criteria": map[string]any{"expr": `slot.display["power-state"] == "on"`}},
		http.StatusUnprocessableEntity)

	// The effective reads mark each field's source.
	var eff struct {
		SystemEventRules []struct {
			Rule     string `json:"rule"`
			RuleID   string `json:"rule_id"`
			Severity string `json:"severity"`
			Fields   map[string]struct {
				From string `json:"from"`
			} `json:"fields"`
			BoundVia []string `json:"bound_via"`
		} `json:"system_event_rules"`
	}
	if err := json.Unmarshal(c.do(deployer, http.MethodGet, "/systems/ser-room-a/system-event-rules", nil, http.StatusOK), &eff); err != nil {
		t.Fatal(err)
	}
	// The shipped system rules reach every system from the platform (#3656);
	// this test is about the rule bound here.
	own := eff.SystemEventRules[:0]
	for _, r := range eff.SystemEventRules {
		if strings.Join(r.BoundVia, ",") != "platform" {
			own = append(own, r)
		}
	}
	eff.SystemEventRules = own
	if len(eff.SystemEventRules) != 1 || eff.SystemEventRules[0].Severity != "high" || eff.SystemEventRules[0].Fields["fire_sustain"].From != "system" ||
		eff.SystemEventRules[0].Fields["severity"].From != "rule" || strings.Join(eff.SystemEventRules[0].BoundVia, ",") != "standard,system" {
		t.Fatalf("ser-room-a's effective rules = %+v", eff)
	}
	// Each row names its rule's uuid, which a rename leaves alone (#4441).
	if eff.SystemEventRules[0].RuleID == "" || eff.SystemEventRules[0].RuleID != created.ID {
		t.Fatalf("effective rule_id = %q, want the rule's id %q", eff.SystemEventRules[0].RuleID, created.ID)
	}
	// A field the platform's binding overrides says so, and the API's own
	// contract names every level a field can come from.
	c.do(ownerTok, http.MethodPatch, "/system-event-rules/builtin/component-outage/bindings/platform", map[string]any{"severity": "warning"}, http.StatusOK)
	if err := json.Unmarshal(c.do(deployer, http.MethodGet, "/systems/ser-room-a/system-event-rules", nil, http.StatusOK), &eff); err != nil {
		t.Fatal(err)
	}
	from := ""
	for _, r := range eff.SystemEventRules {
		if r.Rule == "component-outage" {
			from = r.Fields["severity"].From
		}
	}
	if from != "platform" {
		t.Fatalf("component-outage's severity comes from %q, want the platform", from)
	}
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read openapi.json (run make gen): %v", err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum []any `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse openapi.json: %v", err)
	}
	levels := spec.Components.Schemas["EffectiveFieldBody"].Properties["from"].Enum
	if !slices.Contains(levels, any(from)) {
		t.Errorf("the API says a field comes from one of %v, and a read answered %q", levels, from)
	}
	c.do(deployer, http.MethodGet, "/systems/ser-room-b/system-event-rules", nil, http.StatusNotFound)
	c.do(viewer, http.MethodGet, "/standards/local/ser-std/system-event-rules", nil, http.StatusOK)

	// A preview needs the system in the caller's read: one out of it is the
	// 422 a point that does not exist is, as on every rule kind (#3333).
	c.do(viewer, http.MethodPost, "/system-event-rules:preview", map[string]any{"name": "ser-dark", "system": "ser-room-b"}, http.StatusOK)
	c.do(deployer, http.MethodPost, "/system-event-rules:preview", map[string]any{"name": "ser-dark", "system": "ser-room-b"}, http.StatusUnprocessableEntity)

	// A rule edit its bindings no longer fit is refused, naming the binding.
	if body := c.do(ownerTok, http.MethodPatch, "/system-event-rules/local/ser-dark", map[string]any{"fire_criteria": map[string]any{"expr": `slot.display["power-state"] == "on"`}},
		http.StatusUnprocessableEntity); !strings.Contains(string(body), "ser-room-a") || !strings.Contains(string(body), `\"display\"`) {
		t.Errorf("a rule edit a binding no longer fits: %s, want the binding named", body)
	}

	c.do(deployer, http.MethodDelete, bindings+"/system:ser-room-a", nil, http.StatusNoContent)
	c.do(deployer, http.MethodDelete, bindings+"/system:ser-room-a", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodDelete, bindings+"/standard:ser-std", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/system-event-rules/local/ser-dark", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodGet, "/system-event-rules/local/ser-dark", nil, http.StatusNotFound)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var audited, rules int
	if err := conn.QueryRow(ctx, `select count(*) filter (where resource = 'system_event_rule_binding'), count(*) filter (where resource = 'system_event_rule')
		from audit_log`).Scan(&audited, &rules); err != nil {
		t.Fatal(err)
	}
	if audited != 6 || rules != 2 {
		t.Errorf("%d binding and %d rule audit rows, want 6 (two creates, two overrides, two deletes) and 2 (a create, a delete)", audited, rules)
	}
}

// An overriding criteria on a system binding is an evaluation over the
// system's members, so it takes the caller's component read over every
// member filling a slot it reads (#3253 security review): a caller who may
// update the room but not read its projector may not aim a criteria at the
// projector's keys. An override of severity, enabled or a sustain reads no
// member and is allowed.
func TestASystemBindingCriteriaOverrideTakesTheMembersRead(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "blind-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "blind-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "blind-std"
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "blind-room", StandardID: &std}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	proj := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "blind-proj", ProductName: &proj}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "blind-room", "projection", "blind-proj", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	fire, fired := `slot.projection["power-state"] == "on"`, "rule-fired"
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "blind-rule", FireCriteria: &fire, FireEventType: &fired}, all); err != nil {
		t.Fatal(err)
	}
	// Update over the system alone ("just this"): its member is outside the caller's read.
	deployer := userWithGrants(t, f.ctx, f.dsn, "blind-deployer", []grant{{role: "deploy", scopeKind: "system", scopeID: sys.ID, scopeOp: scope.OpSelf}})
	const bindings = "/system-event-rules/local/blind-rule/bindings"
	f.c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "blind-room", "fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "absent"`}},
		http.StatusForbidden)
	f.c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "blind-room", "severity": "warning", "enabled": false, "fire_sustain": "5s"},
		http.StatusCreated)
	f.c.do(deployer, http.MethodPatch, bindings+"/system:blind-room", map[string]any{"clear_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "present"`}},
		http.StatusForbidden)
	f.c.do(deployer, http.MethodPatch, bindings+"/system:blind-room", map[string]any{"severity": "high"}, http.StatusOK)
	// The owner reads every member: the same override is taken.
	f.c.do(f.owner, http.MethodPatch, bindings+"/system:blind-room", map[string]any{"clear_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "present"`}},
		http.StatusOK)
}

// A rule created bound to a standard is written and bound in one
// transaction (#3253 review): a bind the standard refuses leaves no orphan
// rule behind, so the retry is not a 409.
func TestARuleCreatedBoundToAStandardIsOneWrite(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	for _, name := range []string{"atomic-std", "atomic-bare"} {
		if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "atomic-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	rule := map[string]any{"name": "atomic-dark", "fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "absent"`}, "fire_event_type": "rule-fired",
		"standard": "atomic-bare"}
	if body := f.c.do(f.owner, http.MethodPost, "/system-event-rules", rule, http.StatusUnprocessableEntity); !strings.Contains(string(body), "projection") {
		t.Errorf("an unfit bind at create: %s, want the slot named", body)
	}
	f.c.do(f.owner, http.MethodGet, "/system-event-rules/local/atomic-dark", nil, http.StatusNotFound)
	rule["standard"] = "atomic-std"
	f.c.do(f.owner, http.MethodPost, "/system-event-rules", rule, http.StatusCreated)
	var list struct {
		Bindings []struct {
			Address string `json:"address"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/system-event-rules/local/atomic-dark/bindings", nil, http.StatusOK), &list); err != nil ||
		len(list.Bindings) != 1 || list.Bindings[0].Address != "standard:atomic-std" {
		t.Fatalf("bindings = %+v (%v), want the standard's", list, err)
	}
}
