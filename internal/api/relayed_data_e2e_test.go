package api_test

import (
	"encoding/json"
	"net/http"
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
	want := obsRef{Name: "meetings-cloud", ID: r.service}
	if got := r.read(t, r.owner); got != (through{want, want, want}) {
		t.Errorf("owner sees %+v, want %+v on each", got, want)
	}
	// Can view codec-2, cannot view the service.
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	name := obsRef{Name: "meetings-cloud"}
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
	renamed := obsRef{Name: "meetings-cloud-eu", ID: r.service}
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
