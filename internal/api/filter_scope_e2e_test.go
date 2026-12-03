package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestAFilterNamingALocationOutsideReadMatchesNothing is #3040 for a read's
// filter: GET /alarms?location= resolves the name among the locations the
// caller may read, so a location it cannot read narrows to what a location
// that does not exist narrows to, body for body, rather than telling it which
// of the components it reads sit beneath one it cannot. A caller who reads the
// location still gets its alarms.
func TestAFilterNamingALocationOutsideReadMatchesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "site-hidden", "location_type": "building"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "bar-1", "product": "generic-device", "location": "site-hidden"}, http.StatusCreated)
	if _, err := gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	reader := userWithGrants(t, ctx, dsn, "bar-reader", []grant{{role: "viewer", scopeKind: "component", scopeID: entityID(t, c, owner, "/components", "bar-1")}})
	located := userWithGrants(t, ctx, dsn, "site-reader", []grant{{role: "viewer", scopeKind: "location", scopeID: entityID(t, c, owner, "/locations", "site-hidden")}})

	count := func(raw []byte) int {
		t.Helper()
		var w struct {
			Alarms []json.RawMessage `json:"alarms"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("decode alarms %s: %v", raw, err)
		}
		return len(w.Alarms)
	}
	// The premise: the reader sees the alarm, and cannot open the location.
	if n := count(c.do(reader, http.MethodGet, "/alarms", nil, http.StatusOK)); n != 1 {
		t.Fatalf("the component reader sees %d alarms unfiltered, want 1", n)
	}
	c.do(reader, http.MethodGet, "/locations/site-hidden", nil, http.StatusNotFound)

	hidden := c.do(reader, http.MethodGet, "/alarms?location=site-hidden", nil, http.StatusOK)
	missing := c.do(reader, http.MethodGet, "/alarms?location=site-nowhere", nil, http.StatusOK)
	if string(hidden) != string(missing) {
		t.Errorf("filtering by a location outside read answers %s, by a missing one %s: they must be one answer", hidden, missing)
	}
	if n := count(c.do(located, http.MethodGet, "/alarms?location=site-hidden", nil, http.StatusOK)); n != 1 {
		t.Errorf("a reader of the location filtered by it sees %d alarms, want 1", n)
	}
}
