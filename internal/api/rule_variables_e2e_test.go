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
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Rule criteria read cascaded variables over HTTP (#3255): a rule and a
// system event rule list the variables they read; one the catalog does not
// hold is a 422 naming the criteria, line and column; and the last row of a
// variable a rule reads cannot be deleted (409 naming the rule).
func TestRuleVariablesAPI(t *testing.T) {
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

	c.do(ownerTok, http.MethodPost, "/variables", varReq("max-temperature", "float", "platform", "", 30), http.StatusCreated)
	var made struct {
		Variables []string `json:"variables"`
	}
	raw := c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "too-hot", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": `value > var["max-temperature"]`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	if err := json.Unmarshal(raw, &made); err != nil {
		t.Fatal(err)
	}
	if strings.Join(made.Variables, ",") != "max-temperature" {
		t.Fatalf("the rule reads %v, want [max-temperature]", made.Variables)
	}
	raw = c.do(ownerTok, http.MethodPost, "/system-event-rules", map[string]any{"name": "room-too-hot",
		"fire_criteria": `slot.display["room-temperature"] > var["max-temperature"]`, "fire_event_type": "rule-fired"}, http.StatusCreated)
	made.Variables = nil
	if err := json.Unmarshal(raw, &made); err != nil {
		t.Fatal(err)
	}
	if strings.Join(made.Variables, ",") != "max-temperature" {
		t.Fatalf("the system event rule reads %v, want [max-temperature]", made.Variables)
	}

	var problem struct {
		Errors []struct {
			Location string         `json:"location"`
			Value    map[string]any `json:"value"`
		} `json:"errors"`
	}
	raw = c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "typo", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 1 &&\n  value > var[\"max-temp\"]"}, "fire_event_type": "rule-fired"},
		http.StatusUnprocessableEntity)
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatal(err)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.fire_criteria.expr" ||
		problem.Errors[0].Value["line"] != float64(2) || problem.Errors[0].Value["column"] != float64(11) {
		t.Fatalf("an unknown variable's 422 = %s, want body.fire_criteria.expr at 2:11", raw)
	}

	raw = c.do(ownerTok, http.MethodDelete, "/variables/max-temperature", nil, http.StatusConflict)
	if !strings.Contains(string(raw), "too-hot") || !strings.Contains(string(raw), "room-too-hot") {
		t.Fatalf("the 409 = %s, want it naming both rules", raw)
	}
}
