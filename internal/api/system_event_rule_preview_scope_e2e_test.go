package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A preview is no oracle (#3205, #3253): a caller who may read the rule and
// the room, but not a member of it, gets no outcome for a fill that member is
// in, nor anything it reports. Otherwise a draft criteria over
// the member's keys would read its hidden values back as fire or clear. An
// in-scope caller gets the real outcome.
func TestAPreviewIsNoOracleForAMemberOutsideComponentRead(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "oracle-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "oracle-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "oracle-std"
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "oracle-room", StandardID: &std}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	proj := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "hidden-proj", ProductName: &proj}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "oracle-room", "projection", "hidden-proj", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	fire, fired := `slot.projection["power-state"] == "on"`, "rule-fired"
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "oracle-rule",
		FireCriteria: &fire, FireEventType: &fired}, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.InsertPropertySamples(f.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: "hidden-proj", Key: "signal-state", Value: "absent", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ('rule-author', false, '{"rule:read","system:read"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(f.ctx)
	author := userWithGrants(t, f.ctx, f.dsn, "rule-author-blind", []grant{{role: "rule-author", scopeKind: "system", scopeID: sys.ID}})

	type fill struct {
		Applies bool   `json:"applies"`
		Would   string `json:"would"`
		Missing string `json:"missing"`
		Error   string `json:"error"`
		Slots   []struct {
			Component string            `json:"component"`
			Values    map[string]string `json:"values"`
		} `json:"slots"`
	}
	type preview struct {
		Fills []fill
	}
	ask := func(tok string) preview {
		t.Helper()
		var p struct {
			Owners []struct {
				Fills []fill `json:"fills"`
			} `json:"owners"`
		}
		raw := f.c.do(tok, http.MethodPost, "/system-event-rules:preview", map[string]any{"name": "oracle-rule",
			"system": "oracle-room", "fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "absent"`}}, http.StatusOK)
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Owners) != 1 || len(p.Owners[0].Fills) != 1 {
			t.Fatalf("preview = %s, want one system with one fill", raw)
		}
		return preview{Fills: p.Owners[0].Fills}
	}
	if b := ask(f.owner).Fills[0]; !b.Applies || b.Would != "fire" {
		t.Fatalf("the owner's preview = %+v, want the real outcome, fire", b)
	}
	b := ask(author).Fills[0]
	if b.Applies || b.Would != "hold" || b.Error != "" || b.Slots[0].Component != "" || b.Slots[0].Values != nil {
		t.Fatalf("a caller without the member's read = %+v, want no outcome and nothing the member reports", b)
	}
	// Its reason is the same whatever the member reports, so it says nothing.
	if b.Missing != "a member of this fill is outside your read scope" {
		t.Fatalf("missing = %q", b.Missing)
	}
}

// A preview takes clear_negates as an edit does (#3333): a draft setting a
// saved custom clear back to the negation of the fire criteria previews the
// rule clearing on that negation, not on the saved clear. Giving both is a
// 422, as on update.
func TestAPreviewTakesClearNegates(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "negate-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "negate-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "negate-std"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "negate-room", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	proj := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "negate-proj", ProductName: &proj}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "negate-room", "projection", "negate-proj", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	// The saved clear reads a key the member has not reported, so under it
	// the rule does not apply; under the negation of fire it clears.
	fire, clear, fired := `slot.projection["signal-state"] == "absent"`, `slot.projection["power-state"] == "on"`, "rule-fired"
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "negate-rule",
		FireCriteria: &fire, ClearCriteria: &clear, FireEventType: &fired}, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.InsertPropertySamples(f.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: "negate-proj", Key: "signal-state", Value: "present", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	type fill struct {
		Applies bool   `json:"applies"`
		Would   string `json:"would"`
	}
	ask := func(body map[string]any) fill {
		t.Helper()
		var p struct {
			Owners []struct {
				Fills []fill `json:"fills"`
			} `json:"owners"`
		}
		raw := f.c.do(f.owner, http.MethodPost, "/system-event-rules:preview", body, http.StatusOK)
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Owners) != 1 || len(p.Owners[0].Fills) != 1 {
			t.Fatalf("preview = %s, want one system with one fill", raw)
		}
		return p.Owners[0].Fills[0]
	}
	if got := ask(map[string]any{"name": "negate-rule", "system": "negate-room"}); got.Applies {
		t.Fatalf("under the saved clear the fill reads %+v, want it not to apply (power-state unreported)", got)
	}
	if got := ask(map[string]any{"name": "negate-rule", "system": "negate-room", "clear_negates": true}); !got.Applies || got.Would != "clear" {
		t.Fatalf("under clear_negates the fill reads %+v, want it to apply and clear", got)
	}
	f.c.do(f.owner, http.MethodPost, "/system-event-rules:preview", map[string]any{"name": "negate-rule", "system": "negate-room",
		"clear_negates": true, "clear_criteria": map[string]any{"expr": clear}}, http.StatusUnprocessableEntity)

	// The component event rule preview takes it too: a saved clear that
	// never matches holds the series in force; its negation clears it.
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "negate-pa"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, v := range []string{"down", "up"} {
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "negate-pa",
			Key: "endpoint-reachable", Instance: "tcp", Value: v, TS: now.Add(time.Duration(i-2) * time.Hour)}}); err != nil {
			t.Fatal(err)
		}
	}
	f.c.do(f.owner, http.MethodPost, "/event-rules", map[string]any{"name": "negate-watch", "sample_key": "endpoint-reachable",
		"fire_criteria": map[string]any{"expr": `value == "down"`}, "clear_criteria": map[string]any{"expr": `value == "never"`},
		"fire_event_type": "rule-fired"}, http.StatusCreated)
	event := func(body map[string]any) previewOut {
		t.Helper()
		var out previewOut
		if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/event-rules:preview", body, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := event(map[string]any{"name": "negate-watch", "component": "negate-pa"}); len(got.transitions()) != 0 || len(got.inForce()) != 1 {
		t.Fatalf("under the saved clear the preview reads %+v, want negate-pa held in force", got)
	}
	if got := event(map[string]any{"name": "negate-watch", "component": "negate-pa", "clear_negates": true}); len(got.inForce()) != 0 ||
		len(got.transitions()) != 1 || got.transitions()[0].kind != "clear" {
		t.Fatalf("under clear_negates the preview reads %+v, want negate-pa's up to clear it", got)
	}
	f.c.do(f.owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "negate-watch", "component": "negate-pa",
		"clear_negates": true, "clear_criteria": map[string]any{"expr": `value == "up"`}}, http.StatusUnprocessableEntity)
}
