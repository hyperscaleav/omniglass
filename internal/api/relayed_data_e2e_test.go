package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// relayedRig is the origin rig plus a component (codec-2) that the managing
// component meetings-cloud reports on, with one metric, one event and one log line that
// came through it (#3739). The values are stored as the ingest stores them
// (#3820): on meetings-cloud, under the record zr-2 its relationship links to
// codec-2, which it has described for the last hour.
type relayedRig struct {
	*originRig
	manager, codec string // ids
}

func newRelayedRig(t *testing.T) *relayedRig {
	t.Helper()
	r := &relayedRig{originRig: newOriginRig(t)}
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "codec-2"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "meetings-cloud",
		DownstreamKind: "component", Downstream: "codec-2", Key: "ucc-room-id", Value: "zr-2"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}); err != nil {
		t.Fatal(err)
	}
	r.manager, r.codec = r.componentID(t, "meetings-cloud"), r.componentID(t, "codec-2")
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update manages_relationship set created_at = now() - interval '1 hour' where downstream_component_id = $1`, r.codec); err != nil {
		t.Fatal(err)
	}
	w := storage.PushWriter()
	zr2 := roomRecord(t, r.ctx, conn, "zr-2")
	if err := r.gw.InsertMetricSamples(r.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.manager, Key: "participant-count", Instance: zr2, Value: 4, Source: "http"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertEvents(r.ctx, w, []storage.EventWrite{{OwnerKind: "component", OwnerID: r.manager, Key: "call-started", Instance: zr2, Message: "started", Source: "http", TS: time.Now().UTC().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.manager, Instance: zr2, Source: "rooms-feed", Message: "codec joined", TS: time.Now().UTC().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	return r
}

// roomRecord is the instance a service keeps its room record value under
// (storage.RecordInstance).
func roomRecord(t *testing.T, ctx context.Context, conn *pgx.Conn, value string) string {
	t.Helper()
	var id string
	if err := conn.QueryRow(ctx, `select id::text from property_type where name = 'ucc-room-id'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return storage.RecordInstance(id, value, "")
}

// through is what each read says the value came through, for one reader.
type through struct{ metric, event, log upRef }

func (r *relayedRig) read(t *testing.T, tok string) through {
	t.Helper()
	var out through
	if o := r.metrics(t, tok, "/components/codec-2/metrics")["participant-count"].Origin; o == nil || o.ManagedBy == nil {
		t.Fatalf("metric origin = %+v, want a managing component", o)
	} else {
		out.metric = *o.ManagedBy
	}
	var evs struct {
		Events []struct {
			Origin *originBody `json:"value_origin"`
		} `json:"events"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/codec-2/events", nil, http.StatusOK), &evs); err != nil || len(evs.Events) != 1 || evs.Events[0].Origin == nil || evs.Events[0].Origin.ManagedBy == nil {
		t.Fatalf("events = %+v, %v, want one that names a managing component", evs, err)
	}
	out.event = *evs.Events[0].Origin.ManagedBy
	var logs struct {
		Logs []struct {
			Message   string `json:"message"`
			ManagedBy *upRef `json:"managed_by"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/codec-2/logs", nil, http.StatusOK), &logs); err != nil || len(logs.Logs) != 1 || logs.Logs[0].ManagedBy == nil {
		t.Fatalf("logs = %+v, %v, want one that names a managing component", logs, err)
	}
	out.log = *logs.Logs[0].ManagedBy
	return out
}

// A value, an event and a log line each name the managing component they came
// through by name and id. A reader who can view the component and not the
// managing component sees the name alone. A rename changes the name and never
// the id.
func TestValuesNameTheManagerTheyCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	want := upRef{Name: "meetings-cloud", ID: r.manager, Label: "Meetings Cloud"}
	if got := r.read(t, r.owner); got != (through{want, want, want}) {
		t.Errorf("owner sees %+v, want %+v on each", got, want)
	}
	// Can view codec-2, cannot view the managing component.
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	name := upRef{Name: "meetings-cloud", Label: "Meetings Cloud"}
	if got := r.read(t, codecOnly); got != (through{name, name, name}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and no id on each", got)
	}
	// A rename: the id stays, the name follows.
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update component set name = 'meetings-cloud-eu' where id = $1`, r.manager); err != nil {
		t.Fatal(err)
	}
	renamed := upRef{Name: "meetings-cloud-eu", ID: r.manager, Label: "Meetings Cloud"}
	if got := r.read(t, r.owner); got != (through{renamed, renamed, renamed}) {
		t.Errorf("after a rename the owner sees %+v, want %+v on each", got, renamed)
	}
	// The managing component and the component both viewable: the id shows.
	both := userWithGrants(t, r.ctx, r.dsn, "both", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.codec}, {role: "viewer", scopeKind: "component", scopeID: r.manager}})
	if got := r.read(t, both); got != (through{renamed, renamed, renamed}) {
		t.Errorf("a reader of both sees %+v, want %+v on each", got, renamed)
	}
}

// reportedWire is what the managing component's three reads return, as far as
// the test needs: the owners named.
type reportedWire struct {
	Values []struct {
		Kind, Key, Owner string
		OwnerID          string `json:"owner_id"`
	} `json:"values"`
	Events []struct{ Key, Owner string }     `json:"events"`
	Logs   []struct{ Message, Owner string } `json:"logs"`
	Total  int                               `json:"total"`
}

// reported reads one of the managing component's three reads and returns the
// owners it names ("kind key owner", sorted). It fails on any raw body that
// names an owner in hiddenNames, and on any that counts what is hidden: a count
// would tell one tenant how many rooms another has (revised 2026-12-18).
func (r *relayedRig) reported(t *testing.T, tok, read string, hiddenNames ...string) []string {
	t.Helper()
	raw := r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/"+read, nil, http.StatusOK)
	for _, n := range hiddenNames {
		if strings.Contains(string(raw), n) {
			t.Errorf("%s names %q, which the reader may not view: %s", read, n, raw)
		}
	}
	if strings.Contains(string(raw), `"hidden`) {
		t.Errorf("%s counts what the reader may not view: %s", read, raw)
	}
	var w reportedWire
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range w.Values {
		out = append(out, v.Kind+" "+v.Key+" "+v.Owner)
	}
	for _, e := range w.Events {
		out = append(out, e.Key+" "+e.Owner)
	}
	for _, l := range w.Logs {
		out = append(out, l.Message+" "+l.Owner)
	}
	sort.Strings(out)
	return out
}

// Each of the managing component's reads needs view on both ends (#3739): a
// reader of the managing component alone gets no rows and no count; a reader of
// an owner alone cannot open the managing component; a reader of both sees
// that owner's rows and nothing about the rest. Past data still shows once the
// relationship has ended.
func TestAManagersReportedReadsNeedViewOnBothEndsOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	sysID := entityID(t, r.c, r.owner, "/systems", "boardroom")
	// A metric and a property on the boardroom, a system. The property lands
	// through a batch, which stamps its series as the ingest does.
	var rel string
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if err := conn.QueryRow(r.ctx, `select id::text from manages_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "boardroom-1", Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(r.manager), Relationships: []string{rel},
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "participant-count", Value: 7, Source: "meetings-cloud/http"}},
		Properties: []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: "active", Source: "meetings-cloud/http"}}}}); err != nil {
		t.Fatal(err)
	}
	same := func(who string, got, want []string) {
		t.Helper()
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %v, want %v", who, got, want)
		}
	}

	allValues := []string{"metric participant-count boardroom", "metric participant-count codec-2", "property call-state boardroom"}
	same("owner values", r.reported(t, r.owner, "values"), allValues)
	same("owner events", r.reported(t, r.owner, "events"), []string{"call-started codec-2"})
	got := r.reported(t, r.owner, "logs")
	same("owner logs", got, []string{"codec joined codec-2"})

	// Can view the managing component, nothing it reported on: no rows, no count.
	mgrOnly := userWithGrants(t, r.ctx, r.dsn, "manager-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
	for _, read := range []string{"values", "events", "logs"} {
		if got := r.reported(t, mgrOnly, read, "codec-2", "boardroom"); len(got) != 0 {
			t.Errorf("a reader of the managing component alone, %s: %v, want no rows", read, got)
		}
	}
	var w reportedWire
	if err := json.Unmarshal(r.c.do(mgrOnly, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusOK), &w); err != nil || w.Total != 0 {
		t.Errorf("a reader of the managing component alone: total %d (%v), want 0", w.Total, err)
	}

	// Can view an owner, not the managing component: its page is a 404.
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	for _, read := range []string{"values", "events", "logs"} {
		r.c.do(codecOnly, http.MethodGet, "/components/meetings-cloud/reported/"+read, nil, http.StatusNotFound)
	}

	// Both the managing component and one component.
	withCodec := userWithGrants(t, r.ctx, r.dsn, "manager-and-codec", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.manager}, {role: "viewer", scopeKind: "component", scopeID: r.codec}})
	same("manager and codec values", r.reported(t, withCodec, "values", "boardroom"), []string{"metric participant-count codec-2"})
	same("manager and codec events", r.reported(t, withCodec, "events"), []string{"call-started codec-2"})

	// The managing component and the system, not the component.
	withSystem := userWithGrants(t, r.ctx, r.dsn, "manager-and-system", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.manager}, {role: "viewer", scopeKind: "system", scopeID: sysID}})
	same("manager and system values", r.reported(t, withSystem, "values", "codec-2"), []string{"metric participant-count boardroom", "property call-state boardroom"})

	// Values that landed before a relationship ended still show.
	if _, err := conn.Exec(r.ctx, `update manages_relationship set ended_at = now() where upstream_component_id = $1`, r.manager); err != nil {
		t.Fatal(err)
	}
	same("values after the relationships ended", r.reported(t, r.owner, "values"), allValues)
	same("logs after the relationships ended", r.reported(t, r.owner, "logs"), []string{"codec joined codec-2"})
}

// The Timeline reads log lines through /views:run, and it names the managing
// component a line came through the same way the log routes do (#3739): name
// and id for a reader who can view it, the name alone for one who cannot.
func TestTheViewsLogLaneNamesTheManagerALineCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	lane := func(tok string) *upRef {
		t.Helper()
		var out struct {
			Results []struct {
				Logs []struct {
					Message   string `json:"message"`
					ManagedBy *upRef `json:"managed_by"`
				} `json:"logs"`
			} `json:"results"`
		}
		body := map[string]any{"bindings": []map[string]any{{"primitive": "log", "kind": "component", "refs": []string{"codec-2"}, "window_seconds": 3600}}}
		if err := json.Unmarshal(r.c.do(tok, http.MethodPost, "/views:run", body, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Results) != 1 || len(out.Results[0].Logs) != 1 {
			t.Fatalf("the log lane = %+v, want one line", out)
		}
		return out.Results[0].Logs[0].ManagedBy
	}
	if got := lane(r.owner); got == nil || *got != (upRef{Name: "meetings-cloud", ID: r.manager, Label: "Meetings Cloud"}) {
		t.Errorf("owner sees %+v, want the managing component by name and id", got)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	if got := lane(codecOnly); got == nil || *got != (upRef{Name: "meetings-cloud", Label: "Meetings Cloud"}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and no id", got)
	}
}

// A component says whether it is, or was, the managing component in a manages
// or schedules relationship, so a page asks for what it reported on others only
// then (#3739).
func TestAComponentSaysWhetherItReportsOnOthersOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	var list struct {
		Components []struct {
			Name            string `json:"name"`
			ReportsOnOthers bool   `json:"reports_on_others"`
		} `json:"components"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range list.Components {
		got[c.Name] = c.ReportsOnOthers
	}
	if !got["meetings-cloud"] || got["codec-2"] {
		t.Errorf("reports_on_others = %+v, want the managing component true and the component it reports on false", got)
	}
	var one struct {
		ReportsOnOthers bool `json:"reports_on_others"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud", nil, http.StatusOK), &one); err != nil || !one.ReportsOnOthers {
		t.Errorf("the one read of the managing component: %+v, %v, want reports_on_others", one, err)
	}
	// An ended relationship still counts: what it reported is still its to show.
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update manages_relationship set ended_at = now() where upstream_component_id = $1`, r.manager); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud", nil, http.StatusOK), &one); err != nil || !one.ReportsOnOthers {
		t.Errorf("after its relationship ended: %+v, %v, want reports_on_others still", one, err)
	}
}

// A managing component that reports one key on one system through two of its endpoints
// keeps two series. The list shows both, each with the endpoint it came through
// and its own newest value, so two rows never look like one repeated (#3739).
func TestTwoEndpointsOfOneManagerAreTwoRowsEachWithItsOwnValueOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "meetings-cloud",
		DownstreamKind: "system", Downstream: "boardroom", Key: "ucc-room-id", Value: "zr-9"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	var sysID, rel string
	if err := conn.QueryRow(r.ctx, `select id::text from system where name = 'boardroom'`).Scan(&sysID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(r.ctx, `select id::text from manages_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	for i, ep := range []struct{ source, value string }{{"meetings-cloud/https", "idle"}, {"meetings-cloud/webhook", "active"}} {
		if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "two-endpoints-" + ep.value, Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.manager), Relationships: []string{rel},
			Properties: []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-state", Value: ep.value, Source: ep.source, TS: time.Now().UTC().Add(time.Duration(i-5) * time.Minute)}}}}); err != nil {
			t.Fatal(err)
		}
	}
	var out struct {
		Values []struct {
			Key, Owner, Endpoint string
			Value                json.RawMessage
		} `json:"values"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusOK), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range out.Values {
		if v.Key == "call-state" {
			got[v.Endpoint] = string(v.Value)
		}
	}
	if len(got) != 2 || got["https"] != `"idle"` || got["webhook"] != `"active"` {
		t.Errorf("call-state rows by endpoint = %v, want https idle and webhook active", got)
	}
}

// A value whose relationship has ended still shows, since it did arrive, but it
// says so and does not look current (#3739).
func TestAValueFromAnEndedRelationshipSaysSoOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	ended := func() bool {
		t.Helper()
		var out struct {
			Values []struct {
				Key               string
				RelationshipEnded bool `json:"relationship_ended"`
			} `json:"values"`
		}
		if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, v := range out.Values {
			if v.Key == "participant-count" {
				return v.RelationshipEnded
			}
		}
		t.Fatalf("no participant-count row in %+v", out)
		return false
	}
	if ended() {
		t.Fatal("a live relationship's value says its relationship ended")
	}
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update manages_relationship set ended_at = now() where upstream_component_id = $1`, r.manager); err != nil {
		t.Fatal(err)
	}
	if !ended() {
		t.Error("a value from an ended relationship does not say so")
	}
}

// Every read that names the managing component says its label beside its
// name, so the console reads "UCC Platform" and not "meetings-cloud", and says
// it to a reader who may not open it too, as it does the name (#3739). A
// reported row says the label of the component or system it landed on.
func TestTheManagerAndTheOwnersAreNamedByLabelOverHTTP(t *testing.T) {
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
	if _, err := conn.Exec(r.ctx, `update component set label = 'Codec Two' where id = $1`, r.codec); err != nil {
		t.Fatal(err)
	}
	want := upRef{Name: "meetings-cloud", ID: r.manager, Label: "UCC Platform"}
	if got := r.read(t, r.owner); got != (through{want, want, want}) {
		t.Errorf("owner sees %+v, want %+v on each", got, want)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	noID := upRef{Name: "meetings-cloud", Label: "UCC Platform"}
	if got := r.read(t, codecOnly); got != (through{noID, noID, noID}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and label and no id on each", got)
	}
	// The value's origin sentence reads the label.
	if o := r.metrics(t, r.owner, "/components/codec-2/metrics")["participant-count"].Origin; o == nil || !strings.Contains(o.Summary, "Managed by UCC Platform") {
		t.Errorf("origin = %+v, want a summary that says Managed by UCC Platform", o)
	}
	var vals struct {
		Values []struct {
			Owner      string `json:"owner"`
			OwnerLabel string `json:"owner_label"`
		} `json:"values"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusOK), &vals); err != nil || len(vals.Values) == 0 {
		t.Fatalf("reported values = %+v, %v", vals, err)
	}
	for _, v := range vals.Values {
		if v.Owner == "codec-2" && v.OwnerLabel != "Codec Two" {
			t.Errorf("reported value owner_label = %q, want Codec Two", v.OwnerLabel)
		}
	}
	var logs struct {
		Logs []struct {
			Owner      string `json:"owner"`
			OwnerLabel string `json:"owner_label"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/logs", nil, http.StatusOK), &logs); err != nil || len(logs.Logs) == 0 || logs.Logs[0].OwnerLabel != "Codec Two" {
		t.Errorf("reported logs = %+v, %v, want owner_label Codec Two", logs, err)
	}
	var evs struct {
		Events []struct {
			OwnerLabel string `json:"owner_label"`
		} `json:"events"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud/reported/events", nil, http.StatusOK), &evs); err != nil || len(evs.Events) == 0 || evs.Events[0].OwnerLabel != "Codec Two" {
		t.Errorf("reported events = %+v, %v, want owner_label Codec Two", evs, err)
	}
}

// An occurrence that came through a schedules relationship says scheduled_by
// on the Timeline, and names no managed_by (#3739): the word follows the type
// of the relationship it came through, as a value's origin does.
func TestTheViewsEventLaneSaysScheduledByForAScheduledOccurrenceOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	booking := r.componentID(t, "bookings-cloud")
	sysID := entityID(t, r.c, r.owner, "/systems", "huddle")
	if err := r.gw.InsertEvents(r.ctx, storage.FanoutWriter(booking), []storage.EventWrite{{OwnerKind: "system", OwnerID: sysID, Key: "call-started", Message: "booked", Source: "bookings-cloud/http", TS: time.Now().UTC().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Results []struct {
			Events []struct {
				ManagedBy   *upRef `json:"managed_by"`
				ScheduledBy *upRef `json:"scheduled_by"`
			} `json:"events"`
		} `json:"results"`
	}
	body := map[string]any{"bindings": []map[string]any{{"primitive": "event", "kind": "system", "refs": []string{"huddle"}, "window_seconds": 3600}}}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodPost, "/views:run", body, http.StatusOK), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 || len(out.Results[0].Events) != 1 {
		t.Fatalf("the event lane = %+v, want one occurrence", out)
	}
	e := out.Results[0].Events[0]
	if e.ManagedBy != nil || e.ScheduledBy == nil || *e.ScheduledBy != (upRef{Name: "bookings-cloud", ID: booking, Label: "Booking Calendar"}) {
		t.Errorf("event = managed_by %+v, scheduled_by %+v, want scheduled_by bookings-cloud and no managed_by", e.ManagedBy, e.ScheduledBy)
	}
}
