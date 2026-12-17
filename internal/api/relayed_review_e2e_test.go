package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A reader who may view the service but not the component it reported on must
// not learn the hidden lines' text by watching the count: the count follows the
// time range and nothing else (#3739).
func TestTheHiddenCountDoesNotFollowTheFilterOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.codec, ObservedByID: r.service,
		Severity: "error", Message: "pin 4711 entered", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	tok := userWithGrants(t, r.ctx, r.dsn, "svc-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.service}})
	hidden := func(query string) int {
		t.Helper()
		var w reportedWire
		if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/logs"+query, nil, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w.Hidden
	}
	base := hidden("")
	if base != 2 {
		t.Fatalf("hidden = %d, want the 2 lines on codec-2", base)
	}
	for _, q := range []string{"?q=" + url.QueryEscape("pin 4711"), "?q=" + url.QueryEscape("pin 4712"), "?severity=debug", "?severity=emergency"} {
		if got := hidden(q); got != base {
			t.Errorf("hidden%s = %d, want %d: the count must not follow the filter", q, got, base)
		}
	}
}

// A property reported again with the same value shows when it was last
// reported, not when it last changed (#3739).
func TestAPropertyShowsWhenItWasLastReportedOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	sysID := entityID(t, r.c, r.owner, "/systems", "boardroom")
	var rel string
	if err := conn.QueryRow(r.ctx, `select id::text from observation_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	land := func(id string, at time.Time) {
		t.Helper()
		if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.service), Relationships: []string{rel},
			Properties: []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: "idle", Source: "meetings-cloud/http", TS: at}}}}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	land("a", now.Add(-72*time.Hour))
	land("b", now.Add(-time.Minute))
	var w struct {
		Values []struct {
			Kind       string    `json:"kind"`
			Key        string    `json:"key"`
			ObservedAt time.Time `json:"observed_at"`
		} `json:"values"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusOK), &w); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range w.Values {
		if v.Key != "call-state" {
			continue
		}
		found = true
		if age := now.Sub(v.ObservedAt); age > 5*time.Minute || age < 0 {
			t.Errorf("call-state observed_at is %s ago, want about a minute (it changed 72 hours ago)", age)
		}
	}
	if !found {
		t.Fatalf("no call-state row in %+v", w)
	}
}

// The Timeline reads /views:run, so its events name the service the way its
// log lines do, with the id left off for a reader who may not view it (#3739).
func TestTheViewsEventLaneNamesTheServiceAnEventCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	lane := func(tok string) *obsRef {
		t.Helper()
		var out struct {
			Results []struct {
				Events []struct {
					Key        string  `json:"key"`
					ObservedBy *obsRef `json:"observed_by"`
				} `json:"events"`
			} `json:"results"`
		}
		body := map[string]any{"bindings": []map[string]any{{"primitive": "event", "kind": "component", "refs": []string{"codec-2"}, "window_seconds": 3600}}}
		if err := json.Unmarshal(r.c.do(tok, http.MethodPost, "/views:run", body, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Results) != 1 || len(out.Results[0].Events) != 1 {
			t.Fatalf("the event lane = %+v, want one event", out)
		}
		return out.Results[0].Events[0].ObservedBy
	}
	if got := lane(r.owner); got == nil || *got != (obsRef{Name: "meetings-cloud", ID: r.service, Label: "Generic Device"}) {
		t.Errorf("owner sees %+v, want the service by name, label and id", got)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	if got := lane(codecOnly); got == nil || *got != (obsRef{Name: "meetings-cloud", Label: "Generic Device"}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and label and no id", got)
	}
}

// The events and the logs say when the list stops at its limit, and cap what
// they count as hidden, so a wide range cannot count without end (#3739).
func TestEventsAndLogsSayWhenTheyStopAndCapTheHiddenCountOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	w := storage.FanoutWriter(r.service)
	now := time.Now().UTC()
	var evs []storage.EventWrite
	var lines []storage.LogLineWrite
	for i := 0; i < 1100; i++ {
		at := now.Add(-time.Duration(i+2) * time.Second)
		evs = append(evs, storage.EventWrite{OwnerKind: "component", OwnerID: r.codec, Key: "call-started", Message: fmt.Sprintf("e%d", i), Source: "meetings-cloud/http", TS: at})
		lines = append(lines, storage.LogLineWrite{OwnerKind: "component", OwnerID: r.codec, ObservedByID: r.service, Message: fmt.Sprintf("l%d", i), TS: at})
	}
	if err := r.gw.InsertEvents(r.ctx, w, evs); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, lines); err != nil {
		t.Fatal(err)
	}
	type wire struct {
		Events       []json.RawMessage `json:"events"`
		Logs         []json.RawMessage `json:"logs"`
		Hidden       int               `json:"hidden"`
		HiddenCapped bool              `json:"hidden_capped"`
		More         bool              `json:"more"`
	}
	read := func(tok, which string) (wire, int) {
		t.Helper()
		var got wire
		if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/"+which, nil, http.StatusOK), &got); err != nil {
			t.Fatal(err)
		}
		return got, len(got.Events) + len(got.Logs)
	}
	for _, which := range []string{"events", "logs"} {
		got, n := read(r.owner, which)
		if n != 200 || !got.More || got.Hidden != 0 {
			t.Errorf("%s for the owner: %d rows, more=%v, hidden=%d; want 200 rows and more", which, n, got.More, got.Hidden)
		}
		svcOnly := userWithGrants(t, r.ctx, r.dsn, "svc-only-"+which, []grant{{role: "viewer", scopeKind: "component", scopeID: r.service}})
		got, n = read(svcOnly, which)
		if n != 0 || got.Hidden != 1000 || !got.HiddenCapped {
			t.Errorf("%s for a reader of the service alone: %d rows, hidden=%d capped=%v; want 0, 1000, capped", which, n, got.Hidden, got.HiddenCapped)
		}
	}
}

// A pushed value names its service by label in both sentences, so a console
// can link the label; it was the raw name before, which a label hides (#3739).
func TestAPushedValueNamesTheServiceByLabelOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update component set label = 'UCC Platform' where id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(r.service), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.codec,
		Key: "participant-count", Value: 5, Source: "meetings-cloud/push", TS: time.Now().UTC().Add(time.Second)}}); err != nil {
		t.Fatal(err)
	}
	o := r.metrics(t, r.owner, "/components/codec-2/metrics")["participant-count"].Origin
	if o == nil || o.Kind != "pushed" || o.Summary != "Pushed to the API by UCC Platform." || o.Label != "pushed by UCC Platform" {
		t.Errorf("origin = %+v, want pushed, named by the label in both sentences", o)
	}
}
