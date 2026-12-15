package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

type alarmWire struct {
	ID        string `json:"id"`
	Component string `json:"component"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
	Active    bool   `json:"active"`
	// The acknowledgement a health read carries beside the alarm (#990).
	Acknowledged   bool    `json:"acknowledged"`
	AcknowledgedAt *string `json:"acknowledged_at"`
	AcknowledgedBy string  `json:"acknowledged_by"`
	// The snooze rides beside it (#2448), so a system page offers Snooze or
	// Unsnooze without opening each component.
	SnoozedUntil *string `json:"snoozed_until"`
	SnoozedBy    string  `json:"snoozed_by"`
}

type healthWire struct {
	OwnerKind string `json:"owner_kind"`
	Owner     string `json:"owner"`
	Verdict   string `json:"health"`
	Slots     []struct {
		Name       string      `json:"name"`
		Impact     string      `json:"impact"`
		Quorum     int         `json:"quorum"`
		Satisfying int         `json:"satisfying"`
		Impaired   bool        `json:"impaired"`
		Down       []string    `json:"down"`
		Alarms     []alarmWire `json:"alarms"`
	} `json:"slots"`
	Systems []struct {
		Name    string `json:"name"`
		Verdict string `json:"health"`
	} `json:"systems"`
	Transitions []struct {
		Verdict string `json:"health"`
	} `json:"transitions"`
}

// TestHealthAPI drives the alarm and health surfaces over HTTP as an operator
// would: raise an alarm on a component, watch its system and the location above
// it go degraded, read WHY (the impaired slot, the component the alarm took
// down, and the alarm itself), then clear the alarm and watch everything come
// back. The drill-down from a degraded location to the causing alarm is the
// point of the slice, so it is driven end to end here rather than asserted at
// the gateway. Skipped under -short.
func TestHealthAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// hq (campus) > hq-r1 (room), a system in the room conforming to a standard
	// that wants one table mic, and a room bar staffing it.
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{
		"name": "hq", "location_type": "campus",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{
		"name": "hq-r1", "location_type": "room", "parent": "hq",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/standards", map[string]any{
		"name": "hq-room", "label": "HQ Room",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPatch, "/standards/local/hq-room/slots/table-mic", map[string]any{
		"label": "Table Microphone", "quorum": 1,
		"accepted_types": []string{"video-bar"}, "impact": "outage",
	}, http.StatusOK)
	c.do(ownerTok, http.MethodPost, "/systems", map[string]any{
		"name": "hq-1", "standard_id": "hq-room", "location": "hq-r1",
	}, http.StatusCreated)
	bar := storagetest.MintProduct(t, ctx, gw, "video-bar")
	c.do(ownerTok, http.MethodPost, "/components", map[string]any{
		"name": "bar-1", "product": bar.Name,
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPut, "/systems/hq-1/slots/table-mic/assignments/bar-1", nil, http.StatusNoContent)

	health := func(tok, path string) healthWire {
		t.Helper()
		tick(t, ctx, gw)
		var w healthWire
		if err := json.Unmarshal(c.do(tok, http.MethodGet, path, nil, http.StatusOK), &w); err != nil {
			t.Fatalf("decode health %s: %v", path, err)
		}
		return w
	}

	// Staffed and quiet: healthy, and the impact the standard declared rides along
	// on the slot even while nothing is wrong.
	sys := health(ownerTok, "/systems/hq-1/health")
	if sys.Verdict != "healthy" {
		t.Fatalf("staffed system verdict = %q, want healthy", sys.Verdict)
	}
	if len(sys.Slots) != 1 || sys.Slots[0].Impact != "outage" || sys.Slots[0].Impaired {
		t.Fatalf("slots = %+v, want one table-mic at impact outage, not impaired", sys.Slots)
	}

	// Raise a high alarm on the bar: it impairs the component wholesale
	// (#626), not a named capability, so bar-1 no longer occupies the slot it
	// is assigned to.
	var raised alarmWire
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components/bar-1/alarms", map[string]any{
		"severity": "high", "message": "mic array not responding",
	}, http.StatusCreated), &raised); err != nil {
		t.Fatalf("decode raised alarm: %v", err)
	}
	if !raised.Active || raised.Severity != "high" {
		t.Fatalf("raised alarm = %+v, want an active high", raised)
	}

	// The slot's impact is outage, so the system is an outage the moment its
	// one occupant goes down. What the slot meant is what decides.
	sys = health(ownerTok, "/systems/hq-1/health")
	if sys.Verdict != "outage" {
		t.Fatalf("system verdict = %q, want outage (the impaired slot's declared impact)", sys.Verdict)
	}
	slot := sys.Slots[0]
	if !slot.Impaired || slot.Satisfying != 0 {
		t.Fatalf("slot = %+v, want impaired with nobody satisfying it", slot)
	}
	if len(slot.Down) != 1 || slot.Down[0] != "bar-1" {
		t.Fatalf("down = %v, want the assigned component the alarm took down", slot.Down)
	}
	if len(slot.Alarms) != 1 || slot.Alarms[0].ID != raised.ID {
		t.Fatalf("alarms = %+v, want the causing alarm named", slot.Alarms)
	}
	if a := slot.Alarms[0]; a.Acknowledged || a.AcknowledgedAt != nil || a.AcknowledgedBy != "" {
		t.Fatalf("slot alarm = %+v, want it unacknowledged before anybody acknowledges", a)
	}

	// Acknowledging is orthogonal to cleared (ADR-0109): the alarm stays raised
	// and the slot stays impaired, and the health read now says who looked and
	// when, so the system page needs no trip to each component (#990).
	c.do(ownerTok, http.MethodPost, ackPath("bar-1", raised.ID), nil, http.StatusOK)
	slot = health(ownerTok, "/systems/hq-1/health").Slots[0]
	if len(slot.Alarms) != 1 {
		t.Fatalf("alarms after acknowledge = %+v, want the alarm still raised", slot.Alarms)
	}
	if a := slot.Alarms[0]; !a.Acknowledged || a.AcknowledgedAt == nil || a.AcknowledgedBy == "" {
		t.Fatalf("slot alarm after acknowledge = %+v, want acknowledged, with when and by whom", a)
	}

	// A snooze is read by the health read as well (#2448): an unsnoozed alarm
	// carries none, a snoozed one says until when and by whom.
	if a := slot.Alarms[0]; a.SnoozedUntil != nil || a.SnoozedBy != "" {
		t.Fatalf("slot alarm = %+v, want no snooze before anybody snoozes", a)
	}
	c.do(ownerTok, http.MethodPost, snoozePath("bar-1", raised.ID, "snooze"), map[string]any{"duration": "1h"}, http.StatusOK)
	slot = health(ownerTok, "/systems/hq-1/health").Slots[0]
	if a := slot.Alarms[0]; a.SnoozedUntil == nil || a.SnoozedBy == "" {
		t.Fatalf("slot alarm after snooze = %+v, want snoozed until a time, by whom", a)
	}

	// The system's members read carries each member's own verdict (#940): a
	// system's view polls its members' health here, one request for the
	// system, rather than the whole fleet view.
	memberVerdict := func() string {
		t.Helper()
		var ms struct {
			Members []struct {
				Component       string `json:"component"`
				ComponentHealth string `json:"component_health"`
			} `json:"members"`
		}
		if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/systems/hq-1/members", nil, http.StatusOK), &ms); err != nil {
			t.Fatalf("decode members: %v", err)
		}
		if len(ms.Members) != 1 || ms.Members[0].Component != "bar-1" {
			t.Fatalf("members = %+v, want bar-1 alone", ms.Members)
		}
		return ms.Members[0].ComponentHealth
	}
	if v := memberVerdict(); v != "outage" {
		t.Fatalf("member verdict = %q, want outage (the high alarm took bar-1 down)", v)
	}

	// The system's alarms read is every member's alarms in one request (#940):
	// a system's Activity polls it rather than one read per member.
	systemAlarms := func() []alarmWire {
		t.Helper()
		var w struct {
			System string      `json:"system"`
			Alarms []alarmWire `json:"alarms"`
		}
		if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/systems/hq-1/alarms", nil, http.StatusOK), &w); err != nil {
			t.Fatalf("decode system alarms: %v", err)
		}
		return w.Alarms
	}
	// memberAlarms is the members' alarms on the system's read, apart from
	// the system's own.
	memberAlarms := func(all []alarmWire) []alarmWire {
		var out []alarmWire
		for _, a := range all {
			if a.Component != "" {
				out = append(out, a)
			}
		}
		return out
	}
	all := systemAlarms()
	if got := memberAlarms(all); len(got) != 1 || got[0].ID != raised.ID || !got[0].Active || got[0].Component != "bar-1" {
		t.Fatalf("system alarms = %+v, want bar-1's active alarm", all)
	}
	// The slot rule's alarm is listed beside it, on the system (#3656).
	if len(all) != 2 {
		t.Fatalf("system alarms = %+v, want bar-1's and the slot rule's", all)
	}

	// The bulk read names each system's health under systems, keyed by uuid
	// (ADR-2086): a list's health column reads health, never verdict.
	var bulk struct {
		Systems []struct {
			System string `json:"system"`
			Health string `json:"health"`
		} `json:"systems"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/systems:health", nil, http.StatusOK), &bulk); err != nil {
		t.Fatalf("decode bulk health: %v", err)
	}
	outages := 0
	for _, s := range bulk.Systems {
		if s.System == "" || s.Health == "" {
			t.Fatalf("bulk health entry %+v, want a uuid and a health", s)
		}
		if s.Health == "outage" {
			outages++
		}
	}
	if outages != 1 {
		t.Fatalf("bulk health = %+v, want hq-1 the one system in outage", bulk.Systems)
	}

	// The location rolls up and names the system to drill into.
	loc := health(ownerTok, "/locations/hq/health")
	if loc.Verdict != "outage" {
		t.Fatalf("location verdict = %q, want outage", loc.Verdict)
	}
	if len(loc.Systems) != 1 || loc.Systems[0].Name != "hq-1" || loc.Systems[0].Verdict != "outage" {
		t.Fatalf("location systems = %+v, want hq-1 in outage", loc.Systems)
	}

	// The alarm list is the active set by default and the history with the flag.
	var listed struct {
		Alarms  []alarmWire `json:"alarms"`
		Verdict string      `json:"health"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/bar-1/alarms", nil, http.StatusOK), &listed); err != nil {
		t.Fatalf("decode alarms: %v", err)
	}
	if len(listed.Alarms) != 1 || listed.Alarms[0].ID != raised.ID {
		t.Fatalf("alarms = %+v, want the one raised", listed.Alarms)
	}
	// The list carries the component's own verdict, the one its alarms make
	// (#934): a component's view reads it here, one request, rather than the
	// whole fleet view.
	if listed.Verdict != "outage" {
		t.Fatalf("alarms verdict = %q, want outage (a high alarm is at the outage rank)", listed.Verdict)
	}

	// Clear it: everything comes back, and the cleared row survives in the history.
	c.do(ownerTok, http.MethodDelete, "/components/bar-1/alarms/"+raised.ID, nil, http.StatusNoContent)
	if sys = health(ownerTok, "/systems/hq-1/health"); sys.Verdict != "healthy" {
		t.Fatalf("system after clearing = %q, want healthy", sys.Verdict)
	}
	if loc = health(ownerTok, "/locations/hq/health"); loc.Verdict != "healthy" {
		t.Fatalf("location after clearing = %q, want healthy", loc.Verdict)
	}
	if v := memberVerdict(); v != "healthy" {
		t.Fatalf("member verdict after clearing = %q, want healthy", v)
	}
	// A recently cleared alarm stays on the system's read: Activity explains a
	// past unhealthy stretch with it.
	if got := memberAlarms(systemAlarms()); len(got) != 1 || got[0].ID != raised.ID || got[0].Active {
		t.Fatalf("system alarms after clearing = %+v, want the cleared row kept", got)
	}
	c.do(ownerTok, http.MethodGet, "/systems/no-such/alarms", nil, http.StatusNotFound)
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/bar-1/alarms", nil, http.StatusOK), &listed); err != nil {
		t.Fatalf("decode active alarms: %v", err)
	}
	if len(listed.Alarms) != 0 {
		t.Fatalf("active alarms after clearing = %+v, want none", listed.Alarms)
	}
	if listed.Verdict != "healthy" {
		t.Fatalf("alarms verdict after clearing = %q, want healthy", listed.Verdict)
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/bar-1/alarms?include_cleared=true", nil, http.StatusOK), &listed); err != nil {
		t.Fatalf("decode alarm history: %v", err)
	}
	if len(listed.Alarms) != 1 || listed.Alarms[0].Active {
		t.Fatalf("alarm history = %+v, want the cleared row kept", listed.Alarms)
	}

	// The transition series is transitions and only transitions: incomplete the moment the
	// system was created (it inherited a slot the standard already declared and
	// nobody was filling it, which is a commissioning gap, not a failure, #631),
	// healthy when the bar was assigned, outage on the alarm, healthy on the
	// clear. Four writes moved the verdict; the reads in between added nothing,
	// which is the whole point of recomputing at the write rather than on the
	// page view.
	sys = health(ownerTok, "/systems/hq-1/health")
	want := []string{"incomplete", "healthy", "outage", "healthy"}
	if len(sys.Transitions) != len(want) {
		t.Fatalf("transitions = %+v, want exactly %d transitions, no samples", sys.Transitions, len(want))
	}
	for i, w := range want {
		if sys.Transitions[i].Verdict != w {
			t.Fatalf("transitions = %+v, want %v", sys.Transitions, want)
		}
	}

	// Request faults are named, not 500s.
	c.do(ownerTok, http.MethodPost, "/components/bar-1/alarms", map[string]any{
		"severity": "not-a-severity",
	}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/components/no-such/alarms", map[string]any{
		"severity": "info",
	}, http.StatusNotFound)
	c.do(ownerTok, http.MethodDelete, "/components/bar-1/alarms/"+raised.ID, nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodDelete, "/components/bar-1/alarms/not-a-uuid", nil, http.StatusNotFound)
}

// TestHealthAPIScope proves the health and alarm routes are gated and
// scope-injected like every other surface: a viewer scoped elsewhere gets a
// non-disclosing 404 rather than a forbidden that confirms the thing exists, and
// cannot raise an alarm at all.
func TestHealthAPIScope(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{
		"name": "north", "location_type": "campus",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{
		"name": "south", "location_type": "campus",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/systems", map[string]any{
		"name": "north-sys", "location": "north",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/systems", map[string]any{
		"name": "south-sys", "location": "south",
	}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/components", map[string]any{"name": "north-bar", "product": "generic-device"}, http.StatusCreated)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var northID, northSysID string
	if err := conn.QueryRow(ctx, `select id from location where name = 'north'`).Scan(&northID); err != nil {
		t.Fatalf("north id: %v", err)
	}
	if err := conn.QueryRow(ctx, `select id from system where name = 'north-sys'`).Scan(&northSysID); err != nil {
		t.Fatalf("north-sys id: %v", err)
	}

	// A viewer that can see only the north campus: the *:read floor passes the
	// permission gate, scope injection is what hides the south.
	viewerTok := setupScopedUser(t, ctx, dsn, "viewer-north-health",
		grantSpec{role: "viewer", scopeKind: "location", scopeID: northID},
		grantSpec{role: "viewer", scopeKind: "system", scopeID: northSysID})
	c.do(viewerTok, http.MethodGet, "/locations/north/health", nil, http.StatusOK)
	c.do(viewerTok, http.MethodGet, "/locations/south/health", nil, http.StatusNotFound)
	c.do(viewerTok, http.MethodGet, "/systems/north-sys/health", nil, http.StatusOK)
	c.do(viewerTok, http.MethodGet, "/systems/south-sys/health", nil, http.StatusNotFound)

	// Raising an alarm is a component:update, which a viewer does not carry: the
	// capability fast-reject is a 403 before scope is even consulted.
	c.do(viewerTok, http.MethodPost, "/components/north-bar/alarms", map[string]any{
		"severity": "info",
	}, http.StatusForbidden)
}
