package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A service that pushes its data (#3633): it is one component, and what it
// knows about systems goes in records. Each record lands on the system the
// service's manages relationship names, or nowhere. These tests drive the
// real route over a real bus into a real database.

type recordsE2E struct {
	t     *testing.T
	ctx   context.Context
	dsn   string
	gw    *storage.PG
	conn  *pgx.Conn
	c     *apiClient
	owner string
	ids   map[string]string // system and component ids by name
}

// newRecordsE2E is two services (bookings and other-bookings, each a
// component of a service product), a display, and three systems.
func newRecordsE2E(t *testing.T) *recordsE2E {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	return newRecordsE2EOn(t, seededDSN(t))
}

// newRecordsE2EOn is newRecordsE2E on a database the caller seeded.
func newRecordsE2EOn(t *testing.T, dsn string) *recordsE2E {
	t.Helper()
	ctx := context.Background()
	f := &recordsE2E{t: t, ctx: ctx, dsn: dsn, ids: map[string]string{}}
	gw, err := storage.NewPG(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	f.gw = gw
	if f.conn, err = pgx.Connect(ctx, f.dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.conn.Close(ctx) })
	if _, err := f.conn.Exec(ctx,
		`insert into role (name, official, permissions, inherits) values ('push-only', false, '{telemetry:push}', '{}')`); err != nil {
		t.Fatal(err)
	}
	f.owner = bootstrapOwnerTok(t, ctx, gw)
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(busSrv.Shutdown)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	t.Cleanup(srv.Close)
	f.c = &apiClient{t: t, ctx: ctx, base: srv.URL}

	for _, p := range []struct{ name, kind string }{{"booking-cloud", "service"}, {"plain-display", "device"}} {
		f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": p.name, "label": p.name, "kind": p.kind,
			"component_type": "display"}, http.StatusCreated)
	}
	all := scope.Set{All: true}
	for name, product := range map[string]string{"bookings": "booking-cloud", "other-bookings": "booking-cloud", "display": "plain-display"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &product}, all, all, all, all, all)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		f.ids[name] = c.ID
	}
	for _, name := range []string{"sys-a", "sys-b", "sys-c"} {
		s, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name}, all, all, all)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		f.ids[name] = s.ID
	}
	return f
}

// manage makes service manage system on the record value, by hand, and
// returns the relationship's id.
func (f *recordsE2E) manage(service, value, system string) string {
	f.t.Helper()
	var r relationshipWire
	mustJSON(f.t, f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody(service, value, system), http.StatusCreated), &r)
	return r.ID
}

// pusher is a token that may push as one component and do nothing else.
func (f *recordsE2E) pusher(component string) string {
	f.t.Helper()
	return userWithGrants(f.t, f.ctx, f.dsn, "pusher-"+component, []grant{{role: "push-only", scopeKind: "component", scopeID: f.ids[component]}})
}

func record(value string, count float64) map[string]any {
	return map[string]any{"record_key": map[string]any{"key": "ucc-room-id", "value": value},
		"metrics": []map[string]any{{"name": "booking-count", "value": count}}}
}

// push sends records as component and returns the answer.
func (f *recordsE2E) push(tok, component string, records ...map[string]any) pushResp {
	f.t.Helper()
	var r pushResp
	mustJSON(f.t, f.c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
		"owner": map[string]any{"kind": "component", "ref": component}, "source": "booking-sync", "records": records,
	}, http.StatusAccepted), &r)
	return r
}

// landed is every booking-count stored, as "<owner kind> <owner name>=value".
func (f *recordsE2E) landed() map[string]int {
	f.t.Helper()
	// A row a service keeps under a record names the record (#3820), shown
	// here by its value: the key id before it is no part of these tests.
	rows, err := f.conn.Query(f.ctx, `select m.owner_kind || ' ' || coalesce(s.name, c.name)
			|| case when m.instance = '' then '' else '[' || regexp_replace(m.instance, '^[0-9a-f-]{36}:', '') || ']' end || '=' || m.value
		from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id
		left join system s on s.id = m.system_id left join component c on c.id = m.component_id
		where t.name = 'booking-count'`)
	if err != nil {
		f.t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range all {
		out[r]++
	}
	return out
}

// unmatched is the values of a service's unmatched records.
func (f *recordsE2E) unmatched(service string) map[string]bool {
	f.t.Helper()
	var w struct {
		Records []struct {
			Value string `json:"value"`
		} `json:"records"`
	}
	mustJSON(f.t, f.c.do(f.owner, http.MethodGet, "/components/"+service+"/unmatched", nil, http.StatusOK), &w)
	out := map[string]bool{}
	for _, i := range w.Records {
		out[i.Value] = true
	}
	return out
}

func wantLanded(t *testing.T, got map[string]int, want ...string) {
	t.Helper()
	w := map[string]int{}
	for _, s := range want {
		w[s]++
	}
	if !reflect.DeepEqual(got, w) {
		t.Fatalf("booking-count rows = %v, want %v", got, w)
	}
}

// Each record lands on the system its relationship names, the service's own
// value lands on the service, and a record nothing matches stays on the
// service under the record (#3820) and waits in the service's unmatched
// records. The system's page shows the value and says it
// was pushed.
func TestAServicesRecordsLandOnTheSystemsItManages(t *testing.T) {
	t.Parallel()
	f := newRecordsE2E(t)
	f.manage("bookings", "R-1", "sys-a")
	f.manage("bookings", "R-2", "sys-b")
	tok := f.pusher("bookings")

	var r struct {
		Accepted struct{ Metrics, Properties, Records int }
		Rejected []struct{ Name string }
	}
	mustJSON(t, f.c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
		"owner":   map[string]any{"kind": "component", "ref": "bookings"},
		"metrics": []map[string]any{{"name": "booking-count", "value": 9}},
		"records": []map[string]any{record("R-1", 1), record("R-2", 2), record("R-3", 3),
			{"record_key": map[string]any{"key": "ucc-room-id", "value": "R-1"},
				"metrics":    []map[string]any{{"name": "no-such-key", "value": 1}},
				"properties": []map[string]any{{"name": "booking-state", "value": "booked"}}}},
	}, http.StatusAccepted), &r)
	if r.Accepted.Metrics != 4 || r.Accepted.Properties != 1 || r.Accepted.Records != 4 || len(r.Rejected) != 1 || r.Rejected[0].Name != "no-such-key" {
		t.Fatalf("push = %+v, want 4 metrics and 1 property in 4 records, and no-such-key rejected", r)
	}
	wantLanded(t, f.landed(), "component bookings=9", "component bookings[R-3]=3", "system sys-a=1", "system sys-b=2")
	if got := f.unmatched("bookings"); !reflect.DeepEqual(got, map[string]bool{"R-3": true}) {
		t.Errorf("unmatched = %v, want R-3 alone", got)
	}

	// The value reads as current on the system, and says who pushed it.
	var m struct {
		Metrics []struct {
			effectiveMetricWire
			Origin struct {
				Kind    string `json:"kind"`
				Summary string `json:"summary"`
			} `json:"value_origin"`
		} `json:"metrics"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/systems/sys-a/metrics", nil, http.StatusOK), &m)
	found := false
	for _, x := range m.Metrics {
		if x.MetricTypeName == "booking-count" {
			found = true
			if string(x.Value) != "1" || x.Origin.Kind != "pushed" || x.Origin.Summary != "Pushed to the API by Display." {
				// The managing component is named by its label (Display), as a console links it (#3739).
				t.Errorf("sys-a booking-count = %s, origin %+v; want 1, pushed by its label, Display", x.Value, x.Origin)
			}
		}
	}
	if !found {
		t.Error("sys-a does not show the pushed booking-count as a current value")
	}
}

// A booking service schedules a system (#3633): its records are keyed by
// booking-room-id, and each one lands on the system its schedules row names,
// the same way a manages row routes a record.
func TestABookingServicesRecordsLandOnTheRoomsItSchedules(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	f := newRecordsE2EOn(t, labSeededDSN(t))
	var rel relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", map[string]any{"type": "schedules", "upstream": "bookings",
		"downstream_kind": "system", "downstream": "sys-c", "key": "booking-room-id", "value": "B-1"}, http.StatusCreated), &rel)
	if rel.Type != "schedules" {
		t.Fatalf("made a %q relationship, want schedules", rel.Type)
	}
	booking := func(value string, count float64) map[string]any {
		return map[string]any{"record_key": map[string]any{"key": "booking-room-id", "value": value},
			"metrics": []map[string]any{{"name": "booking-count", "value": count}}}
	}
	r := f.push(f.pusher("bookings"), "bookings", booking("B-1", 4), booking("B-2", 5))
	if r.Accepted.Metrics != 2 || len(r.Rejected) != 0 {
		t.Fatalf("push = %+v, want both records' metrics taken", r)
	}
	wantLanded(t, f.landed(), "system sys-c=4", "component bookings[B-2]=5")
	if got := f.unmatched("bookings"); !reflect.DeepEqual(got, map[string]bool{"B-2": true}) {
		t.Errorf("unmatched = %v, want B-2 alone", got)
	}
}

// The fence (#3633): a push token names one component and can never choose
// where a record lands. Every way of naming another service's record, or
// another owner, lands nothing on a system the service does not manage: a
// record the service does not manage stays on the service (#3820).
func TestAPushTokenNeverDecidesWhereARecordLands(t *testing.T) {
	t.Parallel()
	f := newRecordsE2E(t)
	f.manage("bookings", "R-1", "sys-a")
	f.manage("other-bookings", "R-9", "sys-b")
	tok := f.pusher("bookings")

	// Another service's record, named exactly as that service names it.
	f.push(tok, "bookings", record("R-9", 66))
	wantLanded(t, f.landed(), "component bookings[R-9]=66")
	if got := f.unmatched("bookings"); !got["R-9"] {
		t.Errorf("R-9 is not in the sender's own unmatched list: %v", got)
	}
	if got := f.unmatched("other-bookings"); len(got) != 0 {
		t.Errorf("the other service's unmatched list holds %v, want nothing", got)
	}

	// Pushing as the other service, or as the system, is refused at the door.
	body := func(kind, ref string) map[string]any {
		return map[string]any{"owner": map[string]any{"kind": kind, "ref": ref}, "records": []map[string]any{record("R-9", 66)}}
	}
	f.c.do(tok, http.MethodPost, "/telemetry:push", body("component", "other-bookings"), http.StatusNotFound)
	f.c.do(tok, http.MethodPost, "/telemetry:push", body("component", f.ids["other-bookings"]), http.StatusNotFound)
	f.c.do(tok, http.MethodPost, "/telemetry:push", body("system", "sys-b"), http.StatusUnprocessableEntity)

	// A record that tries to name its own owner is refused, not obeyed.
	for _, extra := range []string{"owner", "system", "downstream"} {
		r := record("R-1", 66)
		r[extra] = map[string]any{"kind": "system", "ref": "sys-b"}
		f.c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
			"owner": map[string]any{"kind": "component", "ref": "bookings"}, "records": []map[string]any{r}}, http.StatusUnprocessableEntity)
	}
	// Nor can the token make or end a relationship, or see one.
	f.c.do(tok, http.MethodPost, "/relationships", manageSystemBody("bookings", "R-9", "sys-b"), http.StatusForbidden)
	f.c.do(tok, http.MethodGet, "/components/bookings/unmatched", nil, http.StatusForbidden)
	wantLanded(t, f.landed(), "component bookings[R-9]=66")

	// The answer to a matched record and to an unmatched one is the same, so
	// a token learns nothing about what its service manages.
	if matched, not := f.push(tok, "bookings", record("R-1", 1)), f.push(tok, "bookings", record("R-404", 1)); !reflect.DeepEqual(matched, not) {
		t.Errorf("a matched record answers %+v and an unmatched one %+v, want the same", matched, not)
	}
	wantLanded(t, f.landed(), "component bookings[R-9]=66", "system sys-a=1", "component bookings[R-404]=1")
}

// A relationship routes records only while it is live: a record pushed after
// it ends stays on the service, and one pushed before it was made is not
// moved by making it: it stays on the service under the record (#3820). The
// next push is what lands on the system.
func TestARecordLandsOnlyWhileItsRelationshipIsLive(t *testing.T) {
	t.Parallel()
	f := newRecordsE2E(t)
	tok := f.pusher("bookings")

	// Pushed first, then matched: the early value stays in no system.
	f.push(tok, "bookings", record("R-1", 1))
	wantLanded(t, f.landed(), "component bookings[R-1]=1")
	id := f.manage("bookings", "R-1", "sys-a")
	wantLanded(t, f.landed(), "component bookings[R-1]=1")
	if got := f.unmatched("bookings"); len(got) != 0 {
		t.Errorf("unmatched after the relationship was made = %v, want nothing", got)
	}
	f.push(tok, "bookings", record("R-1", 2))
	wantLanded(t, f.landed(), "component bookings[R-1]=1", "system sys-a=2")

	// Ended: the next push stays on the service and waits unmatched again.
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+id, nil, http.StatusNoContent)
	f.push(tok, "bookings", record("R-1", 3))
	wantLanded(t, f.landed(), "component bookings[R-1]=1", "system sys-a=2", "component bookings[R-1]=3")
	if got := f.unmatched("bookings"); !got["R-1"] {
		t.Errorf("unmatched after the end = %v, want R-1", got)
	}

	// Matched to another system: only what is pushed from now on lands there.
	f.manage("bookings", "R-1", "sys-c")
	f.push(tok, "bookings", record("R-1", 4))
	wantLanded(t, f.landed(), "component bookings[R-1]=1", "system sys-a=2", "component bookings[R-1]=3", "system sys-c=4")
}

// A push owned by a system is refused, and the refusal says what to do
// instead. Nothing of the batch lands. A component pushing its own values
// lands as it always did.
func TestASystemCannotOwnAPush(t *testing.T) {
	t.Parallel()
	f := newRecordsE2E(t)
	body := func(kind, ref string) map[string]any {
		return map[string]any{"owner": map[string]any{"kind": kind, "ref": ref},
			"metrics": []map[string]any{{"name": "booking-count", "value": 5}}}
	}
	resp := string(f.c.do(f.owner, http.MethodPost, "/telemetry:push", body("system", "sys-a"), http.StatusUnprocessableEntity))
	for _, want := range []string{"owner.kind system is refused", "Push as the service", "records", "relationship"} {
		if !strings.Contains(resp, want) {
			t.Errorf("the refusal does not say %q: %s", want, resp)
		}
	}
	for _, kind := range []string{"location", "outpost", "rooms"} {
		resp := string(f.c.do(f.owner, http.MethodPost, "/telemetry:push", body(kind, "anything"), http.StatusUnprocessableEntity))
		if !strings.Contains(resp, "use component") {
			t.Errorf("owner.kind %s: %s", kind, resp)
		}
	}
	wantLanded(t, f.landed())
	f.c.do(f.pusher("display"), http.MethodPost, "/telemetry:push", body("component", "display"), http.StatusAccepted)
	wantLanded(t, f.landed(), "component display=5")

	// A push grant on a system pushes as nothing: not as the system, and not
	// as the components in it.
	onSystem := userWithGrants(t, f.ctx, f.dsn, "on-system", []grant{{role: "push-only", scopeKind: "system", scopeID: f.ids["sys-a"]}})
	f.c.do(onSystem, http.MethodPost, "/telemetry:push", body("component", "display"), http.StatusNotFound)
	// One who can read the component but not push as it is told so.
	reader := userWithGrants(t, f.ctx, f.dsn, "reader", []grant{{role: "viewer", scopeKind: "all"},
		{role: "push-only", scopeKind: "component", scopeID: f.ids["bookings"]}})
	f.c.do(reader, http.MethodPost, "/telemetry:push", body("component", "display"), http.StatusForbidden)
}

// A malformed record refuses the whole batch with a reason, so a sender
// never loses part of one without knowing.
func TestARecordIsHeldToItsShape(t *testing.T) {
	t.Parallel()
	f := newRecordsE2E(t)
	f.manage("bookings", "R-1", "sys-a")
	refuse := func(name, component string, records []map[string]any, want string) {
		t.Helper()
		resp := string(f.c.do(f.owner, http.MethodPost, "/telemetry:push", map[string]any{
			"owner": map[string]any{"kind": "component", "ref": component}, "records": records}, http.StatusUnprocessableEntity))
		if !strings.Contains(resp, want) {
			t.Errorf("%s: refusal %s does not say %q", name, resp, want)
		}
	}
	good := record("R-1", 1)
	refuse("from a display", "display", []map[string]any{good}, "only a service can send records")
	refuse("no value", "bookings", []map[string]any{good, {"record_key": map[string]any{"key": "ucc-room-id", "value": "R-2"}}}, "carries no value")
	unknown := record("R-1", 1)
	unknown["record_key"] = map[string]any{"key": "no-such-key", "value": "R-1"}
	refuse("an unknown key", "bookings", []map[string]any{good, unknown}, "not a registered property type")
	refuse("a control character", "bookings", []map[string]any{record("R-1\x00", 1)}, "record_key")
	refuse("an empty value", "bookings", []map[string]any{record("", 1)}, "record_key")
	bad := record("R-1", 1)
	bad["metrics"] = []map[string]any{{"name": "booking-count", "instance": "https", "value": 1}}
	refuse("an endpoint as the instance", "bookings", []map[string]any{bad}, "names a transport")
	// A refusal of a record's value says which record it is about, as the
	// sender named it.
	const which = `record ucc-room-id \"R-7\"`
	bad = record("R-7", 1)
	bad["metrics"] = []map[string]any{{"name": "booking-count", "instance": "https", "value": 1}}
	refuse("which record names the endpoint", "bookings", []map[string]any{good, bad}, which)
	bad = record("R-7", 1)
	bad["properties"] = []map[string]any{{"name": "booking-state", "value": "no-such-state"}}
	refuse("which record holds the bad property", "bookings", []map[string]any{good, bad}, which+`: property \"booking-state\"`)
	// A record a service pushes is observed by the push, never by one of the
	// service's endpoints: an endpoint's rows are live only while its driver
	// emits the key, which a pushed record's key never is, so the value would
	// land and every owner-level read would drop it.
	f.c.do(f.owner, http.MethodPost, "/endpoints", map[string]any{"transport": "https", "component": "bookings",
		"params": map[string]any{"target": "127.0.0.1:1"}}, http.StatusCreated)
	resp := string(f.c.do(f.owner, http.MethodPost, "/telemetry:push", map[string]any{
		"owner": map[string]any{"kind": "component", "ref": "bookings"}, "source": "https", "records": []map[string]any{good}},
		http.StatusUnprocessableEntity))
	if !strings.Contains(resp, "a record names no endpoint") {
		t.Errorf("records with an endpoint as the source: refusal %s does not say a record names no endpoint", resp)
	}
	many := make([]map[string]any, 1001)
	for i := range many {
		many[i] = record(fmt.Sprintf("R-%d", i), 1)
	}
	refuse("too many", "bookings", many, "at most 1000")

	// The keys only Omniglass writes are refused in a record too.
	r := record("R-1", 1)
	r["metrics"] = []map[string]any{{"name": "heard-age-ratio", "value": 0}}
	r["properties"] = []map[string]any{{"name": "health", "value": "healthy"}}
	if got := f.push(f.owner, "bookings", r); len(got.Rejected) != 2 || got.Accepted.Metrics+got.Accepted.Properties != 0 {
		t.Errorf("server-written keys in a record: %+v, want both rejected", got)
	}
	// Each value left out says which record it was in; one of the service's own
	// names none.
	r = record("R-7", 1)
	r["metrics"] = []map[string]any{{"name": "no-such-metric", "value": 1}}
	var got struct {
		Rejected []map[string]any `json:"rejected"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/telemetry:push", map[string]any{
		"owner":   map[string]any{"kind": "component", "ref": "bookings"},
		"metrics": []map[string]any{{"name": "no-such-metric", "value": 1}}, "records": []map[string]any{r}}, http.StatusAccepted), &got)
	if len(got.Rejected) != 2 || got.Rejected[0]["record_key"] != nil ||
		!reflect.DeepEqual(got.Rejected[1]["record_key"], map[string]any{"key": "ucc-room-id", "value": "R-7"}) {
		t.Errorf("rejected = %v, want the service's own value with no record, then the one of record R-7", got.Rejected)
	}
	wantLanded(t, f.landed())
}
