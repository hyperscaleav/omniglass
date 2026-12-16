package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A system event rule has what every rule kind has (#3333): a version that
// bumps on an edit, the warnings its criteria compile with, its live state
// (firings, open alarms and streaks, each on a system with the fill's
// members) and a rename that moves only its address, another rule's
// explains following it.
func TestASystemEventRuleHasStateRenameVersionAndWarnings(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	all := scope.Set{All: true}
	std := "st-std"
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: std}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", std, storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "st-room", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	prod := storagetest.MintProduct(t, ctx, gw, "projector").Name
	proj, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "st-proj", ProductName: &prod}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(ctx, "", "st-room", "projection", "st-proj", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	type ruleBody struct {
		Name             string            `json:"name"`
		Version          int               `json:"version"`
		Explains         []string          `json:"explains"`
		CriteriaWarnings []json.RawMessage `json:"criteria_warnings"`
		OpenAlarms       int               `json:"open_alarms"`
	}
	read := func(raw []byte) ruleBody {
		t.Helper()
		var b ruleBody
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	made := read(c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "dark", "standard": std, "severity": "high",
		"fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "absent"`}, "fire_event_type": "rule-fired"}, http.StatusCreated))
	if made.Version != 1 {
		t.Fatalf("a new rule's version = %d, want 1", made.Version)
	}
	c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "routing", "explains": []string{"dark"},
		"fire_criteria": map[string]any{"expr": `slot.projection["signal-state"] == "flicker"`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	if v := read(c.do(owner, http.MethodPatch, "/system-event-rules/local/dark", map[string]any{"label": "Dark"}, http.StatusOK)).Version; v != 2 {
		t.Fatalf("after an edit the version = %d, want 2", v)
	}
	warm := read(c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "warm",
		"fire_criteria": map[string]any{"expr": `slot.projection["room-temperature"] == 21.5`}, "fire_event_type": "rule-fired"}, http.StatusCreated))
	if len(warm.CriteriaWarnings) != 1 {
		t.Fatalf("== against a decimal compiles with %d warnings, want 1", len(warm.CriteriaWarnings))
	}

	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: proj.ID,
		Key: "signal-state", Value: "absent", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := gw.SweepStandardRules(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Firings []struct {
			System  string `json:"system"`
			Members []struct {
				Slot      string `json:"slot"`
				Component string `json:"component"`
			} `json:"members"`
		} `json:"firings"`
		Open []struct {
			AlarmID  string `json:"alarm_id"`
			System   string `json:"system"`
			Severity string `json:"severity"`
		} `json:"open"`
		Pending []json.RawMessage `json:"pending"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/system-event-rules/local/dark/state", nil, http.StatusOK), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Firings) != 1 || st.Firings[0].System != "st-room" || len(st.Firings[0].Members) != 1 ||
		st.Firings[0].Members[0].Slot != "projection" || st.Firings[0].Members[0].Component != "st-proj" ||
		len(st.Open) != 1 || st.Open[0].Severity != "high" || st.Pending == nil {
		t.Fatalf("the state = %+v, want one firing and one open high alarm on st-room naming st-proj", st)
	}
	alarm := st.Open[0].AlarmID

	renamed := read(c.do(owner, http.MethodPost, "/system-event-rules/local/dark:rename", map[string]any{"name": "dark-room"}, http.StatusOK))
	if renamed.Name != "dark-room" || renamed.Version != 2 || renamed.OpenAlarms != 1 {
		t.Fatalf("renamed = %+v, want dark-room at version 2 still holding its alarm", renamed)
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/system-event-rules/local/dark-room/state", nil, http.StatusOK), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Open) != 1 || st.Open[0].AlarmID != alarm {
		t.Fatalf("after the rename the state = %+v, want the same alarm %s", st, alarm)
	}
	if e := read(c.do(owner, http.MethodGet, "/system-event-rules/local/routing", nil, http.StatusOK)).Explains; len(e) != 1 || e[0] != "dark-room" {
		t.Fatalf("routing explains %v after the rename, want [dark-room]", e)
	}
	c.do(owner, http.MethodPost, "/system-event-rules/local/routing:rename", map[string]any{"name": "warm"}, http.StatusConflict)
	c.do(owner, http.MethodGet, "/system-event-rules/local/dark/state", nil, http.StatusNotFound)
}
