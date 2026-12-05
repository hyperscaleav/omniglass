package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A standard's rules are authored over HTTP (#3205): create carries the
// criteria, severity and sustains in its body, update changes them, and delete
// removes the rule. Every spec field rides the request body as the generated
// schema declares it, so none is refused as an unknown property.
func TestAStandardRuleIsCreatedUpdatedAndDeletedOverHTTP(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "rule-http-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "rule-http-std", storage.SystemSlotSpec{Name: "projection", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	type rule struct {
		Name          string `json:"name"`
		Label         string `json:"label"`
		FireCriteria  string `json:"fire_criteria"`
		ClearCriteria string `json:"clear_criteria"`
		FireSustain   int    `json:"fire_sustain_seconds"`
		ClearSustain  int    `json:"clear_sustain_seconds"`
		Severity      string `json:"severity"`
		Message       string `json:"message"`
		Enabled       bool   `json:"enabled"`
	}
	decode := func(raw []byte) rule {
		t.Helper()
		var r rule
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	base := "/standards/local/rule-http-std/rules"

	created := decode(f.c.do(f.owner, http.MethodPost, base, map[string]any{
		"name":                 "no-picture",
		"label":                "No picture",
		"fire_criteria":        `slot.projection["signal-state"] == "absent"`,
		"fire_sustain_seconds": 30,
		"severity":             "high",
		"message":              "The projector shows no picture",
	}, http.StatusCreated))
	if created.Name != "no-picture" || created.Label != "No picture" || created.Severity != "high" ||
		created.FireSustain != 30 || created.Message != "The projector shows no picture" || !created.Enabled ||
		created.FireCriteria != `slot.projection["signal-state"] == "absent"` {
		t.Fatalf("created = %+v, want every field it was given", created)
	}

	updated := decode(f.c.do(f.owner, http.MethodPatch, base+"/no-picture", map[string]any{
		"severity":              "warning",
		"clear_criteria":        `slot.projection["signal-state"] == "present"`,
		"clear_sustain_seconds": 10,
		"enabled":               false,
	}, http.StatusOK))
	if updated.Severity != "warning" || updated.ClearSustain != 10 || updated.Enabled ||
		updated.ClearCriteria != `slot.projection["signal-state"] == "present"` || updated.FireSustain != 30 {
		t.Fatalf("updated = %+v, want the patched fields changed and the rest kept", updated)
	}

	f.c.do(f.owner, http.MethodDelete, base+"/no-picture", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodGet, base+"/no-picture", nil, http.StatusNotFound)
}
