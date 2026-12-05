package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

type windowedWire struct {
	Owner struct {
		Name string `json:"name"`
	} `json:"owner"`
	Key          string                         `json:"key"`
	ValueType    string                         `json:"value_type"`
	Window       string                         `json:"window"`
	Zone         string                         `json:"zone"`
	CurrentSpan  struct{ Start, End time.Time } `json:"current_span"`
	PreviousSpan struct{ Start, End time.Time } `json:"previous_span"`
	Current      *struct {
		Value float64   `json:"value"`
		At    time.Time `json:"at"`
	} `json:"current"`
	Previous *struct {
		Value float64   `json:"value"`
		At    time.Time `json:"at"`
	} `json:"previous"`
	Change      *float64  `json:"change"`
	CoveredFrom time.Time `json:"covered_from"`
}

func windowedPath(ref, key, window string) string {
	return "/views/windowed-value?" + url.Values{"kind": {"component"}, "ref": {ref}, "key": {key}, "window": {window}, "zone": {"UTC"}}.Encode()
}

// The windowed value route reads a component's key this month against last,
// is gated by view:read and the kind's read, and resolves the owner only in
// that read's scope.
func TestViewsWindowedValue(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	// Roles load with the first request: mint them before it.
	noView := f.customRoleTok(t, "component-reader", []string{"component:read"})
	noKind := f.customRoleTok(t, "view-only", []string{"view:read"})
	now := time.Now().UTC()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var locA string
	if err := conn.QueryRow(f.ctx, `select id::text from location where name = 'loc-a'`).Scan(&locA); err != nil {
		t.Fatalf("loc-a: %v", err)
	}
	conn.Close(f.ctx)
	if _, err := f.gw.UpsertSettingBinding(f.ctx, "", "platform", "retention", map[string]any{"metric_days": 90}, nil); err != nil {
		t.Fatalf("retention: %v", err)
	}
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	lastEnd := monthStart.Add(-time.Hour)
	// Inside the current month and no later than now, so the first minute of a
	// month cannot put it before the boundary.
	current := now.Add(-time.Minute)
	if current.Before(monthStart) {
		current = monthStart
	}
	if err := f.gw.InsertMetricSamples(f.ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "codec-a", Key: "room-temperature", Value: 18, Source: "t", TS: lastEnd},
		{OwnerKind: "component", OwnerID: "codec-a", Key: "room-temperature", Value: 21, Source: "t", TS: current},
		{OwnerKind: "component", OwnerID: "codec-b", Key: "room-temperature", Value: 99, Source: "t", TS: now.Add(-time.Minute)},
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var got windowedWire
	if err := json.Unmarshal(f.c.do(f.ownerTok, http.MethodGet, windowedPath("codec-a", "room-temperature", "month"), nil, http.StatusOK), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Owner.Name != "codec-a" || got.Window != "month" || got.Zone != "UTC" || got.ValueType != "number" || !got.CurrentSpan.Start.Equal(monthStart) || !got.PreviousSpan.End.Equal(monthStart) {
		t.Fatalf("read: %+v", got)
	}
	if got.CoveredFrom.IsZero() || got.CoveredFrom.After(got.PreviousSpan.End) {
		t.Fatalf("covered_from %v, want the tier's floor before the previous span's end", got.CoveredFrom)
	}
	if got.Current == nil || got.Current.Value != 21 || got.Previous == nil || got.Previous.Value != 18 || got.Change == nil || *got.Change != 3 {
		t.Fatalf("current %+v previous %+v change %v", got.Current, got.Previous, got.Change)
	}

	// The gate: view:read and the kind's read, each.
	if status, _ := f.c.send(noView, http.MethodGet, windowedPath("codec-a", "room-temperature", "month"), nil); status != http.StatusForbidden {
		t.Fatalf("without view:read: %d, want 403", status)
	}
	if status, body := f.c.send(noKind, http.MethodGet, windowedPath("codec-a", "room-temperature", "month"), nil); status != http.StatusForbidden || !strings.Contains(string(body), "component:read") {
		t.Fatalf("without component:read: %d %s, want a 403 naming it", status, body)
	}

	// The scope: a group A viewer reads codec-a, and codec-b is the 404 an
	// absent component is.
	viewer := setupScopedViewer(t, f.ctx, f.dsn, "group-a-viewer", "viewer", "location", locA)
	f.c.do(viewer, http.MethodGet, windowedPath("codec-a", "room-temperature", "month"), nil, http.StatusOK)
	for _, ref := range []string{"codec-b", "no-such-codec"} {
		if status, body := f.c.send(viewer, http.MethodGet, windowedPath(ref, "room-temperature", "month"), nil); status != http.StatusNotFound {
			t.Fatalf("ref %s: %d %s, want the non-disclosing 404", ref, status, body)
		}
	}

	// Refusals: a window outside the vocabulary and an unknown key.
	if status, _ := f.c.send(f.ownerTok, http.MethodGet, windowedPath("codec-a", "room-temperature", "fortnight"), nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("bad window: %d, want 422", status)
	}
	// default names a rule owner's default window, resolved per owner: the
	// read refuses it in the caller's terms, not the parser's.
	if status, body := f.c.send(f.ownerTok, http.MethodGet, windowedPath("codec-a", "room-temperature", "default"), nil); status != http.StatusUnprocessableEntity ||
		!strings.Contains(string(body), "the windowed read takes a standard window; default is resolved per rule owner, not here") || !strings.Contains(string(body), "query.window") {
		t.Fatalf("window default: %d %s, want a 422 at query.window saying default is resolved per rule owner", status, body)
	}
	zone := "/views/windowed-value?" + url.Values{"kind": {"component"}, "ref": {"codec-a"}, "key": {"room-temperature"}, "window": {"month"}, "zone": {"Mars/Olympus"}}.Encode()
	if status, body := f.c.send(f.ownerTok, http.MethodGet, zone, nil); status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "query.zone") || strings.Contains(string(body), "query.window") {
		t.Fatalf("bad zone: %d %s, want a 422 at query.zone", status, body)
	}
	if status, _ := f.c.send(f.ownerTok, http.MethodGet, windowedPath("codec-a", "no-such-key", "month"), nil); status != http.StatusNotFound {
		t.Fatalf("unknown key: %d, want 404", status)
	}
}
