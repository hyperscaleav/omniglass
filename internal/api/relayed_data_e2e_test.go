package api_test

import (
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

// relayedRig is the origin rig plus a component (codec-2) that the service
// meetings-cloud reports on, with one metric, one event and one log line that
// came through it (#3739).
type relayedRig struct {
	*originRig
	service, codec string // ids
}

func newRelayedRig(t *testing.T) *relayedRig {
	t.Helper()
	r := &relayedRig{originRig: newOriginRig(t)}
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "codec-2"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "observation", Upstream: "meetings-cloud",
		DownstreamKind: "component", Downstream: "codec-2", Key: "ucc-room-id", Value: "zr-2"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}); err != nil {
		t.Fatal(err)
	}
	r.service, r.codec = r.componentID(t, "meetings-cloud"), r.componentID(t, "codec-2")
	w := storage.FanoutWriter(r.service)
	if err := r.gw.InsertMetricSamples(r.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.codec, Key: "participant-count", Value: 4, Source: "meetings-cloud/http"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertEvents(r.ctx, w, []storage.EventWrite{{OwnerKind: "component", OwnerID: r.codec, Key: "call-started", Message: "started", Source: "meetings-cloud/http", TS: time.Now().UTC().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.codec, ObservedByID: r.service, Source: "rooms-feed", Message: "codec joined", TS: time.Now().UTC().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	return r
}

// through is what each read says the value came through, for one reader.
type through struct{ metric, event, log obsRef }

func (r *relayedRig) read(t *testing.T, tok string) through {
	t.Helper()
	var out through
	if o := r.metrics(t, tok, "/components/codec-2/metrics")["participant-count"].Origin; o == nil || o.ObservedBy == nil {
		t.Fatalf("metric origin = %+v, want a service", o)
	} else {
		out.metric = *o.ObservedBy
	}
	var evs struct {
		Events []struct {
			Origin *originBody `json:"value_origin"`
		} `json:"events"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/codec-2/events", nil, http.StatusOK), &evs); err != nil || len(evs.Events) != 1 || evs.Events[0].Origin == nil || evs.Events[0].Origin.ObservedBy == nil {
		t.Fatalf("events = %+v, %v, want one that names a service", evs, err)
	}
	out.event = *evs.Events[0].Origin.ObservedBy
	var logs struct {
		Logs []struct {
			Message    string  `json:"message"`
			ObservedBy *obsRef `json:"observed_by"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/codec-2/logs", nil, http.StatusOK), &logs); err != nil || len(logs.Logs) != 1 || logs.Logs[0].ObservedBy == nil {
		t.Fatalf("logs = %+v, %v, want one that names a service", logs, err)
	}
	out.log = *logs.Logs[0].ObservedBy
	return out
}

// A value, an event and a log line each name the service they came through by
// name and id. A reader who can view the component and not the service sees
// the name alone. A rename changes the name and never the id.
func TestValuesNameTheServiceTheyCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	want := obsRef{Name: "meetings-cloud", ID: r.service, Label: "Generic Device"}
	if got := r.read(t, r.owner); got != (through{want, want, want}) {
		t.Errorf("owner sees %+v, want %+v on each", got, want)
	}
	// Can view codec-2, cannot view the service.
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	name := obsRef{Name: "meetings-cloud", Label: "Generic Device"}
	if got := r.read(t, codecOnly); got != (through{name, name, name}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and no id on each", got)
	}
	// A rename: the id stays, the name follows.
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update component set name = 'meetings-cloud-eu' where id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	renamed := obsRef{Name: "meetings-cloud-eu", ID: r.service, Label: "Generic Device"}
	if got := r.read(t, r.owner); got != (through{renamed, renamed, renamed}) {
		t.Errorf("after a rename the owner sees %+v, want %+v on each", got, renamed)
	}
	// The service and the component both viewable: the id shows.
	both := userWithGrants(t, r.ctx, r.dsn, "both", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.codec}, {role: "viewer", scopeKind: "component", scopeID: r.service}})
	if got := r.read(t, both); got != (through{renamed, renamed, renamed}) {
		t.Errorf("a reader of both sees %+v, want %+v on each", got, renamed)
	}
}

// reportedWire is what the service's three reads return, as far as the test
// needs: the owners named and the count of what is hidden.
type reportedWire struct {
	Values []struct {
		Kind, Key, Owner string
		OwnerID          string `json:"owner_id"`
	} `json:"values"`
	Events []struct{ Key, Owner string }     `json:"events"`
	Logs   []struct{ Message, Owner string } `json:"logs"`
	Total  int                               `json:"total"`
	Hidden int                               `json:"hidden"`
}

// reported reads one of the service's three reads and returns the owners it
// names ("kind key owner", sorted) and the hidden count. It fails on any raw
// body that names an owner in hiddenNames.
func (r *relayedRig) reported(t *testing.T, tok, read string, hiddenNames ...string) ([]string, int) {
	t.Helper()
	raw := r.c.do(tok, http.MethodGet, "/components/meetings-cloud/reported/"+read, nil, http.StatusOK)
	for _, n := range hiddenNames {
		if strings.Contains(string(raw), n) {
			t.Errorf("%s names %q, which the reader may not view: %s", read, n, raw)
		}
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
	return out, w.Hidden
}

// Each of the service's reads needs view on both ends (#3739): a reader of the
// service alone gets counts and no name; a reader of an owner alone cannot
// open the service; a reader of both sees that owner's rows and a count of the
// rest. Past data still shows once the relationship has ended.
func TestAServicesReportedReadsNeedViewOnBothEndsOverHTTP(t *testing.T) {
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
	if err := conn.QueryRow(r.ctx, `select id::text from observation_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "boardroom-1", Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(r.service), Relationships: []string{rel},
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
	got, hidden := r.reported(t, r.owner, "values")
	same("owner values", got, allValues)
	if hidden != 0 {
		t.Errorf("owner: hidden %d, want 0", hidden)
	}
	got, _ = r.reported(t, r.owner, "events")
	same("owner events", got, []string{"call-started codec-2"})
	got, _ = r.reported(t, r.owner, "logs")
	same("owner logs", got, []string{"codec joined codec-2"})

	// Can view the service, nothing it reported on.
	svcOnly := userWithGrants(t, r.ctx, r.dsn, "service-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.service}})
	for read, wantHidden := range map[string]int{"values": 3, "events": 1, "logs": 1} {
		got, hidden := r.reported(t, svcOnly, read, "codec-2", "boardroom")
		if len(got) != 0 || hidden != wantHidden {
			t.Errorf("a reader of the service alone, %s: %v hidden %d, want no rows and %d hidden", read, got, hidden, wantHidden)
		}
	}

	// Can view an owner, not the service: the service's page is a 404.
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	for _, read := range []string{"values", "events", "logs"} {
		r.c.do(codecOnly, http.MethodGet, "/components/meetings-cloud/reported/"+read, nil, http.StatusNotFound)
	}

	// Both the service and one component.
	withCodec := userWithGrants(t, r.ctx, r.dsn, "service-and-codec", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.service}, {role: "viewer", scopeKind: "component", scopeID: r.codec}})
	got, hidden = r.reported(t, withCodec, "values", "boardroom")
	same("service and codec values", got, []string{"metric participant-count codec-2"})
	if hidden != 2 {
		t.Errorf("service and codec: hidden %d, want the boardroom's 2", hidden)
	}
	got, hidden = r.reported(t, withCodec, "events")
	same("service and codec events", got, []string{"call-started codec-2"})
	if hidden != 0 {
		t.Errorf("service and codec events: hidden %d, want 0", hidden)
	}

	// The service and the system, not the component.
	withSystem := userWithGrants(t, r.ctx, r.dsn, "service-and-system", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.service}, {role: "viewer", scopeKind: "system", scopeID: sysID}})
	got, hidden = r.reported(t, withSystem, "values", "codec-2")
	same("service and system values", got, []string{"metric participant-count boardroom", "property call-state boardroom"})
	if hidden != 1 {
		t.Errorf("service and system: hidden %d, want the codec's 1", hidden)
	}

	// Values that landed before a relationship ended still show.
	if _, err := conn.Exec(r.ctx, `update observation_relationship set ended_at = now() where upstream_component_id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	got, _ = r.reported(t, r.owner, "values")
	same("values after the relationships ended", got, allValues)
	got, _ = r.reported(t, r.owner, "logs")
	same("logs after the relationships ended", got, []string{"codec joined codec-2"})
}

// The Timeline reads log lines through /views:run, and it names the service a
// line came through the same way the log routes do (#3739): name and id for a
// reader who can view the service, the name alone for one who cannot.
func TestTheViewsLogLaneNamesTheServiceALineCameThroughOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	lane := func(tok string) *obsRef {
		t.Helper()
		var out struct {
			Results []struct {
				Logs []struct {
					Message    string  `json:"message"`
					ObservedBy *obsRef `json:"observed_by"`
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
		return out.Results[0].Logs[0].ObservedBy
	}
	if got := lane(r.owner); got == nil || *got != (obsRef{Name: "meetings-cloud", ID: r.service, Label: "Generic Device"}) {
		t.Errorf("owner sees %+v, want the service by name and id", got)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	if got := lane(codecOnly); got == nil || *got != (obsRef{Name: "meetings-cloud", Label: "Generic Device"}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and no id", got)
	}
}

// A component says whether it is, or was, the service in an observation
// relationship, so a page asks for what it reported on others only then (#3739).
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
		t.Errorf("reports_on_others = %+v, want the service true and the component it reports on false", got)
	}
	var one struct {
		ReportsOnOthers bool `json:"reports_on_others"`
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud", nil, http.StatusOK), &one); err != nil || !one.ReportsOnOthers {
		t.Errorf("the one read of the service: %+v, %v, want reports_on_others", one, err)
	}
	// An ended relationship still counts: what it reported is still its to show.
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update observation_relationship set ended_at = now() where upstream_component_id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud", nil, http.StatusOK), &one); err != nil || !one.ReportsOnOthers {
		t.Errorf("after its relationship ended: %+v, %v, want reports_on_others still", one, err)
	}
}

// A service that reports one key on one system through two of its endpoints
// keeps two series. The list shows both, each with the endpoint it came through
// and its own newest value, so two rows never look like one repeated (#3739).
func TestTwoEndpointsOfOneServiceAreTwoRowsEachWithItsOwnValueOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "observation", Upstream: "meetings-cloud",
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
	if err := conn.QueryRow(r.ctx, `select id::text from observation_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	for i, ep := range []struct{ source, value string }{{"meetings-cloud/https", "idle"}, {"meetings-cloud/webhook", "active"}} {
		if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "two-endpoints-" + ep.value, Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.service), Relationships: []string{rel},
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
	if _, err := conn.Exec(r.ctx, `update observation_relationship set ended_at = now() where upstream_component_id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	if !ended() {
		t.Error("a value from an ended relationship does not say so")
	}
}

// Every read that names the service says its label beside its name, so the
// console reads "UCC Platform" and not "meetings-cloud", and says it to a
// reader who may not open the service too, as it does the name (#3739). A
// reported row says the label of the component or system it landed on.
func TestTheServiceAndTheOwnersAreNamedByLabelOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update component set label = 'Meetings Cloud' where id = $1`, r.service); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(r.ctx, `update component set label = 'Codec Two' where id = $1`, r.codec); err != nil {
		t.Fatal(err)
	}
	want := obsRef{Name: "meetings-cloud", ID: r.service, Label: "Meetings Cloud"}
	if got := r.read(t, r.owner); got != (through{want, want, want}) {
		t.Errorf("owner sees %+v, want %+v on each", got, want)
	}
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	noID := obsRef{Name: "meetings-cloud", Label: "Meetings Cloud"}
	if got := r.read(t, codecOnly); got != (through{noID, noID, noID}) {
		t.Errorf("a reader of the component alone sees %+v, want the name and label and no id on each", got)
	}
	// The value's origin sentence reads the label.
	if o := r.metrics(t, r.owner, "/components/codec-2/metrics")["participant-count"].Origin; o == nil || !strings.Contains(o.Summary, "observed by Meetings Cloud") {
		t.Errorf("origin = %+v, want a summary that says observed by Meetings Cloud", o)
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
