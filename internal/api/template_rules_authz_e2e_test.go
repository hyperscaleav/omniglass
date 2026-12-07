package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A template that carries system event rules writes them into the rule
// catalog and binds each to the new standard (#3333), so creating from it
// takes what those writes take: rule:create on an all-scope grant and the
// standard binding's own permissions. A caller holding standard:create alone
// is refused with a 403 and nothing lands, while a template with no rules
// still creates; a caller holding the rule and binding permissions creates
// the standard with its rules.
func TestCreateFromATemplateWithRulesTakesTheRuleWrites(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	for name, perms := range map[string][]string{
		"standard-maker":      {"standard:create,read"},
		"standard-rule-maker": {"standard:create,read,update", "rule:create,read", "system:read,update", "component:read"},
	} {
		if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("insert role %s: %v", name, err)
		}
	}
	conn.Close(ctx)
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	maker := userWithGrants(t, ctx, dsn, "std-maker", []grant{{role: "standard-maker", scopeKind: "all"}})
	ruleMaker := userWithGrants(t, ctx, dsn, "std-rule-maker", []grant{{role: "standard-rule-maker", scopeKind: "all"}})

	ruleCount := func() int {
		t.Helper()
		var out struct {
			Rules []struct {
				Name string `json:"name"`
			} `json:"system_event_rules"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/system-event-rules", nil, http.StatusOK), &out); err != nil {
			t.Fatalf("decode rules: %v", err)
		}
		return len(out.Rules)
	}
	rulesBefore := ruleCount()

	// The template read says which rules a create writes, so the console
	// names the permissions a start takes before it is tried.
	ruleNames := func(name string) []string {
		t.Helper()
		var tm struct {
			Standard struct {
				Rules []string `json:"rules"`
			} `json:"standard"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/templates/"+name, nil, http.StatusOK), &tm); err != nil {
			t.Fatalf("decode template %s: %v", name, err)
		}
		return tm.Standard.Rules
	}
	if rs := ruleNames("meeting-room"); len(rs) == 0 {
		t.Fatalf("meeting-room's template names no rules, want the ones a create writes")
	}
	if rs := ruleNames("simple-meeting-room"); len(rs) != 0 {
		t.Fatalf("simple-meeting-room's template names rules %v, want none", rs)
	}

	c.do(maker, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "meeting-room"}, http.StatusForbidden)
	c.do(owner, http.MethodGet, "/standards/local/meeting-room", nil, http.StatusNotFound)
	if n := ruleCount(); n != rulesBefore {
		t.Fatalf("a refused create wrote %d system event rules", n-rulesBefore)
	}

	// A template with no rules writes none, so standard:create is enough.
	c.do(maker, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "simple-meeting-room"}, http.StatusCreated)

	c.do(ruleMaker, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "meeting-room"}, http.StatusCreated)
	if n := ruleCount(); n <= rulesBefore {
		t.Fatalf("a create with the rule writes wrote no system event rule")
	}
}
