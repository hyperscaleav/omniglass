package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The events and logs reads take the page's time range (#2750): since and until
// narrow them, neither given is the last 24 hours, and since after until is a 400.
func TestEventAndLogReadsTakeTheTimeRange(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	all := scope.Set{All: true}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "range-room"}, all, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "range-bar"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if err := gw.AddMember(ctx, "", "range-room", "range-bar", all, all, all, all); err != nil {
		t.Fatalf("add member: %v", err)
	}

	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour)
	if err := gw.InsertEvents(ctx, storage.PushWriter(), []storage.EventWrite{
		{OwnerKind: "component", OwnerID: "range-bar", Key: "call-started", Message: "old call", Source: "xapi", TS: old},
		{OwnerKind: "component", OwnerID: "range-bar", Key: "call-started", Message: "recent call", Source: "xapi", TS: now.Add(-2 * time.Minute)},
	}); err != nil {
		t.Fatalf("insert events: %v", err)
	}
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "range-bar", Source: "syslog", Severity: "info", Message: "recent line", TS: now.Add(-2 * time.Minute)},
	}); err != nil {
		t.Fatalf("insert logs: %v", err)
	}

	rfc := func(d time.Time) string { return url.QueryEscape(d.Format(time.RFC3339)) }
	count := func(path, field string) int {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, path, nil, http.StatusOK), &body); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(body[field], &rows); err != nil {
			t.Fatalf("decode %s rows: %v", path, err)
		}
		return len(rows)
	}

	for _, base := range []string{"/components/range-bar", "/systems/range-room"} {
		if got := count(base+"/events", "events"); got != 1 {
			t.Errorf("%s/events default: want the one event of the last 24 hours, got %d", base, got)
		}
		wide := "?since=" + rfc(now.Add(-96*time.Hour))
		if got := count(base+"/events"+wide, "events"); got != 2 {
			t.Errorf("%s/events since 96h ago: want 2, got %d", base, got)
		}
		past := "?since=" + rfc(now.Add(-96*time.Hour)) + "&until=" + rfc(now.Add(-48*time.Hour))
		if got := count(base+"/events"+past, "events"); got != 1 {
			t.Errorf("%s/events over the old range: want only the old event, got %d", base, got)
		}
		if got := count(base+"/logs", "logs"); got != 1 {
			t.Errorf("%s/logs default: want the recent line, got %d", base, got)
		}
		gone := "?since=" + rfc(now.Add(-3*time.Hour)) + "&until=" + rfc(now.Add(-2*time.Hour))
		if got := count(base+"/logs"+gone, "logs"); got != 0 {
			t.Errorf("%s/logs over an earlier hour: want none, got %d", base, got)
		}
		for _, p := range []string{"/events", "/logs"} {
			bad := "?since=" + rfc(now) + "&until=" + rfc(now.Add(-time.Hour))
			c.do(ownerTok, http.MethodGet, base+p+bad, nil, http.StatusBadRequest)
		}
	}
}
