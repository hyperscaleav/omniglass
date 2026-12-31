package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A reader who may view the managing component but not the component it
// reported on learns nothing of the hidden lines: no row, and no count that
// could follow the filter or the range (#3739, revised 2026-12-18).
func TestNoCountOfHiddenLinesWhateverTheFilterOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	// A word, not a number: the response also carries the server's random port
	// (in $schema), so a number can show up there with nothing leaked (#4466).
	const secret = "swordfish"
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.codec, UpstreamID: r.manager,
		Severity: "error", Message: "pin " + secret + " entered", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	tok := userWithGrants(t, r.ctx, r.dsn, "mgr-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
	for _, q := range []string{"", "?q=" + url.QueryEscape("pin "+secret), "?q=" + url.QueryEscape("pin marlin"), "?severity=debug", "?severity=emergency"} {
		raw := r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/logs"+q, nil, http.StatusOK)
		var w reportedWire
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		if len(w.Logs) != 0 || strings.Contains(string(raw), `"hidden`) || strings.Contains(string(raw), secret) {
			t.Errorf("logs%s = %s, want no rows and no count", q, raw)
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
	if err := conn.QueryRow(r.ctx, `select id::text from manages_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	land := func(id string, at time.Time) {
		t.Helper()
		if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.manager), Relationships: []string{rel},
			Properties: []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: "idle", Source: "meetings-cloud/http", TS: at, Record: linkedRecord(t, r.ctx, conn, rel)}}}}); err != nil {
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

// The Timeline reads /views:run, so its events name the managing component the way its
// log lines do, with the id left off for a reader who may not view it (#3739).
func TestTheViewsEventLaneNamesTheManagerAnEventCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	lane := func(tok string) *upRef {
		t.Helper()
		var out struct {
			Results []struct {
				Events []struct {
					Key       string `json:"key"`
					ManagedBy *upRef `json:"managed_by"`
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
		return out.Results[0].Events[0].ManagedBy
	}
	if got := lane(r.owner); got == nil || *got != (upRef{Name: "meetings-cloud", ID: r.manager, Label: "Meetings Cloud"}) {
		t.Errorf("owner sees %+v, want the managing component by name, label and id", got)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	if got := lane(codecOnly); got == nil || *got != (upRef{Name: "meetings-cloud", Label: "Meetings Cloud"}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and label and no id", got)
	}
}

// The events and the logs say when the list stops at its limit, and a reader
// of the managing component alone gets no rows and no count (#3739).
func TestEventsAndLogsSayWhenTheyStopAndCountNothingHiddenOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	w := storage.FanoutWriter(r.manager)
	now := time.Now().UTC()
	var evs []storage.EventWrite
	var lines []storage.LogLineWrite
	for i := 0; i < 1100; i++ {
		at := now.Add(-time.Duration(i+2) * time.Second)
		evs = append(evs, storage.EventWrite{OwnerKind: "component", OwnerID: r.codec, Key: "call-started", Message: fmt.Sprintf("e%d", i), Source: "meetings-cloud/http", TS: at})
		lines = append(lines, storage.LogLineWrite{OwnerKind: "component", OwnerID: r.codec, UpstreamID: r.manager, Message: fmt.Sprintf("l%d", i), TS: at})
	}
	if err := r.gw.InsertEvents(r.ctx, w, evs); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, lines); err != nil {
		t.Fatal(err)
	}
	type wire struct {
		Events []json.RawMessage `json:"events"`
		Logs   []json.RawMessage `json:"logs"`
		More   bool              `json:"more"`
	}
	read := func(tok, which string) (wire, int) {
		t.Helper()
		raw := r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/"+which, nil, http.StatusOK)
		if strings.Contains(string(raw), `"hidden`) {
			t.Errorf("%s counts what is hidden: %.200s", which, raw)
		}
		var got wire
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got, len(got.Events) + len(got.Logs)
	}
	for _, which := range []string{"events", "logs"} {
		got, n := read(r.owner, which)
		if n != 200 || !got.More {
			t.Errorf("%s for the owner: %d rows, more=%v; want 200 rows and more", which, n, got.More)
		}
		mgrOnly := userWithGrants(t, r.ctx, r.dsn, "mgr-only-"+which, []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
		got, n = read(mgrOnly, which)
		if n != 0 || got.More {
			t.Errorf("%s for a reader of the managing component alone: %d rows, more=%v; want none", which, n, got.More)
		}
	}
}

// A pushed value names its managing component by label in both sentences, so a
// console can link the label; it was the raw name before, which a label hides
// (#3739).
func TestAPushedValueNamesTheManagerByLabelOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update component set label = 'UCC Platform' where id = $1`, r.manager); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(r.manager), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.codec,
		Key: "participant-count", Value: 5, Source: "meetings-cloud/push", TS: time.Now().UTC().Add(time.Second)}}); err != nil {
		t.Fatal(err)
	}
	o := r.metrics(t, r.owner, "/components/codec-2/metrics")["participant-count"].Origin
	if o == nil || o.Kind != "pushed" || o.Summary != "Pushed to the API by UCC Platform." || o.Label != "pushed by UCC Platform" {
		t.Errorf("origin = %+v, want pushed, named by the label in both sentences", o)
	}
}

// A managing component's reads take one owner as a filter, so a side panel
// reads what it reported on that one thing (#3739). The owner is a component or a
// system, by name or uuid, held to its own tier's view; one the reader cannot
// view answers as one that does not exist.
func TestAManagersReportedReadsTakeOneOwnerOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	sysID := entityID(t, r.c, r.owner, "/systems", "boardroom")
	var rel string
	if err := conn.QueryRow(r.ctx, `select id::text from manages_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "own-1", Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(r.manager), Relationships: []string{rel},
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "participant-count", Value: 7, Source: "meetings-cloud/http", Record: linkedRecord(t, r.ctx, conn, rel)}},
		Events:  []storage.EventWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-started", Message: "boardroom call", Source: "meetings-cloud/http", Record: linkedRecord(t, r.ctx, conn, rel)}}}}); err != nil {
		t.Fatal(err)
	}
	get := func(tok, read, q string, status int) []byte {
		t.Helper()
		return r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/"+read+q, nil, status)
	}
	owners := func(raw []byte) []string {
		var w reportedWire
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range w.Values {
			out = append(out, v.Owner)
		}
		for _, e := range w.Events {
			out = append(out, e.Owner)
		}
		for _, l := range w.Logs {
			out = append(out, l.Owner)
		}
		sort.Strings(out)
		return out
	}
	same := func(what string, got, want []string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	same("values on codec-2", owners(get(r.owner, "values", "?owner_kind=component&owner=codec-2", 200)), []string{"codec-2"})
	same("values on boardroom, by uuid", owners(get(r.owner, "values", "?owner_kind=system&owner="+sysID, 200)), []string{"boardroom"})
	same("events on boardroom", owners(get(r.owner, "events", "?owner_kind=system&owner=boardroom", 200)), []string{"boardroom"})
	same("events on codec-2", owners(get(r.owner, "events", "?owner_kind=component&owner=codec-2", 200)), []string{"codec-2"})
	same("logs on codec-2", owners(get(r.owner, "logs", "?owner_kind=component&owner=codec-2", 200)), []string{"codec-2"})
	same("logs on a system, which keeps none", owners(get(r.owner, "logs", "?owner_kind=system&owner=boardroom", 200)), nil)
	// The two tiers do not share a name space: a component's ref is not a system.
	get(r.owner, "values", "?owner_kind=system&owner=codec-2", http.StatusNotFound)
	get(r.owner, "values", "?owner=codec-2", http.StatusUnprocessableEntity)
	get(r.owner, "values", "?owner_kind=component", http.StatusUnprocessableEntity)

	// A reader of the managing component alone cannot view codec-2: the same
	// answer as an owner that does not exist, and the unfiltered read names
	// nothing and counts nothing.
	svcOnly := userWithGrants(t, r.ctx, r.dsn, "svc-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
	hiddenOne := get(svcOnly, "values", "?owner_kind=component&owner=codec-2", http.StatusNotFound)
	missing := get(svcOnly, "values", "?owner_kind=component&owner=no-such-thing", http.StatusNotFound)
	var a, b map[string]any
	_ = json.Unmarshal(hiddenOne, &a)
	_ = json.Unmarshal(missing, &b)
	delete(a, "detail")
	delete(b, "detail")
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("an owner the reader cannot view answers %s, an absent one %s: they must match", hiddenOne, missing)
	}
	if strings.Contains(string(hiddenOne), "codec-2") && !strings.Contains(string(missing), "codec-2") {
		t.Errorf("the refusal names the owner it hides: %s", hiddenOne)
	}
	if raw := get(svcOnly, "values", "", http.StatusOK); strings.Contains(string(raw), `"hidden`) || strings.Contains(string(raw), "codec-2") {
		t.Errorf("the unfiltered read names or counts what it hides: %s", raw)
	}
	// An owner the managing component never reported on is a viewable thing with nothing from it.
	same("values on a thing it does not manage", owners(get(r.owner, "values", "?owner_kind=component&owner=meetings-cloud", 200)), nil)
}
