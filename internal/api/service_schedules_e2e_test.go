package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type scheduleOut struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	Namespace string `json:"namespace"`
	Official  bool   `json:"official"`
	TimeZone  string `json:"time_zone"`
	Weekly    struct {
		Monday []struct{ From, To string } `json:"monday"`
	} `json:"weekly"`
	Dates []struct {
		Date string `json:"date"`
	} `json:"dates"`
}

type effectiveScheduleOut struct {
	ServiceSchedule scheduleOut `json:"service_schedule"`
	Source          struct {
		Kind  string  `json:"kind"`
		ID    *string `json:"id"`
		Name  string  `json:"name"`
		Label string  `json:"label"`
	} `json:"source"`
	AssignedHere bool `json:"assigned_here"`
	Candidates   []struct {
		OwnerKind       string  `json:"owner_kind"`
		OwnerID         *string `json:"owner_id"`
		OwnerName       string  `json:"owner_name"`
		Winner          bool    `json:"winner"`
		ServiceSchedule struct {
			Name string `json:"name"`
		} `json:"service_schedule"`
	} `json:"candidates"`
}

// TestServiceScheduleAPI drives the service schedule catalog and its
// assignments over HTTP (#4172): every reader lists the catalog and the
// built-in always is there; the catalog writes need an all-scope grant;
// assigning one is the owner's own update permission inside its scope; the
// closest assignment wins and the read says where it came from, without naming
// a place the reader cannot open.
func TestServiceScheduleAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	viewer := setupAllViewer(t, ctx, dsn, "sched-viewer")

	// The catalog: the built-in is there, official, around the clock in UTC.
	var list struct {
		ServiceSchedules []scheduleOut `json:"service_schedules"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/service-schedules", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.ServiceSchedules) != 1 || list.ServiceSchedules[0].Name != "always" || !list.ServiceSchedules[0].Official ||
		list.ServiceSchedules[0].Namespace != "builtin" || list.ServiceSchedules[0].TimeZone != "UTC" || list.ServiceSchedules[0].Label != "Always" {
		t.Fatalf("catalog = %+v, want only the built-in always", list.ServiceSchedules)
	}
	var plat struct {
		OwnerKind       string `json:"owner_kind"`
		ServiceSchedule struct {
			Name string `json:"name"`
		} `json:"service_schedule"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/platform/service-schedule", nil, http.StatusOK), &plat); err != nil || plat.OwnerKind != "platform" || plat.ServiceSchedule.Name != "always" {
		t.Fatalf("platform schedule = %+v (%v), want always", plat, err)
	}

	// The platform's own read is the platform tier's (platform:read), which a
	// viewer does not hold; a viewer still reads what applies to a place.
	c.do(viewer, http.MethodGet, "/platform/service-schedule", nil, http.StatusForbidden)

	// Create: a viewer cannot; the owner can; bad input and a taken name are refused.
	body := map[string]any{"name": "campus-hours", "label": "Campus hours", "time_zone": "America/Denver",
		"weekly": map[string]any{"monday": []map[string]string{{"from": "07:00", "to": "18:00"}}},
		"dates":  []map[string]any{{"date": "2026-12-25"}}}
	c.do(viewer, http.MethodPost, "/service-schedules", body, http.StatusForbidden)
	var created scheduleOut
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/service-schedules", body, http.StatusCreated), &created); err != nil {
		t.Fatal(err)
	}
	if created.Official || created.Namespace != "local" || created.TimeZone != "America/Denver" || len(created.Weekly.Monday) != 1 || len(created.Dates) != 1 {
		t.Fatalf("created = %+v", created)
	}
	c.do(ownerTok, http.MethodPost, "/service-schedules", body, http.StatusConflict)
	c.do(ownerTok, http.MethodPost, "/service-schedules", map[string]any{"name": "bad-zone", "time_zone": "Mars/Olympus", "weekly": map[string]any{}}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/service-schedules", map[string]any{"name": "bad-span", "time_zone": "UTC",
		"weekly": map[string]any{"friday": []map[string]string{{"from": "18:00", "to": "07:00"}}}}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/service-schedules", map[string]any{"namespace": "builtin", "name": "mine", "time_zone": "UTC", "weekly": map[string]any{}}, http.StatusUnprocessableEntity)
	var one scheduleOut
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/service-schedules/local/campus-hours", nil, http.StatusOK), &one); err != nil || one.ID != created.ID {
		t.Fatalf("get = %+v (%v)", one, err)
	}
	c.do(viewer, http.MethodGet, "/service-schedules/local/nope", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodPatch, "/service-schedules/builtin/always", map[string]any{"label": "Mine"}, http.StatusConflict)
	c.do(ownerTok, http.MethodDelete, "/service-schedules/builtin/always", nil, http.StatusConflict)

	// A holder of every service_schedule permission on one place alone still
	// writes no entry: one entry reaches many places. It still reads the catalog.
	campus := mustLocation(t, c, ownerTok, "campus", "campus", "")
	bldg := mustLocation(t, c, ownerTok, "bldg", "building", "campus")
	mustLocation(t, c, ownerTok, "spare", "campus", "")
	inBldg := setupScopedUser(t, ctx, dsn, "bldg-owner", grantSpec{role: "owner", scopeKind: "location", scopeID: bldg})
	c.do(inBldg, http.MethodGet, "/service-schedules", nil, http.StatusOK)
	c.do(inBldg, http.MethodPost, "/service-schedules", map[string]any{"name": "bldg-hours", "time_zone": "UTC", "weekly": map[string]any{}}, http.StatusForbidden)
	c.do(inBldg, http.MethodPatch, "/service-schedules/local/campus-hours", map[string]any{"label": "x"}, http.StatusForbidden)
	c.do(inBldg, http.MethodDelete, "/service-schedules/local/campus-hours", nil, http.StatusForbidden)

	// Assign: the viewer cannot; the owner can; an unknown schedule is a 422.
	c.do(viewer, http.MethodPut, "/locations/campus/service-schedule", map[string]any{"service_schedule": "campus-hours"}, http.StatusForbidden)
	c.do(ownerTok, http.MethodPut, "/locations/campus/service-schedule", map[string]any{"service_schedule": "no-such"}, http.StatusUnprocessableEntity)
	var asg struct {
		OwnerKind       string `json:"owner_kind"`
		OwnerName       string `json:"owner_name"`
		ServiceSchedule struct {
			Name string `json:"name"`
		} `json:"service_schedule"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPut, "/locations/campus/service-schedule", map[string]any{"service_schedule": "campus-hours"}, http.StatusOK), &asg); err != nil ||
		asg.OwnerKind != "location" || asg.OwnerName != "campus" || asg.ServiceSchedule.Name != "campus-hours" {
		t.Fatalf("assignment = %+v (%v)", asg, err)
	}
	c.do(ownerTok, http.MethodPut, "/locations/campus/service-schedule", map[string]any{"service_schedule": created.ID}, http.StatusOK)
	c.do(ownerTok, http.MethodDelete, "/service-schedules/local/campus-hours", nil, http.StatusConflict)

	// A system in bldg, and a component in it.
	c.do(ownerTok, http.MethodPost, "/systems", map[string]any{"name": "sys-a", "location": "bldg"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/components", map[string]any{"name": "comp-a", "system": "sys-a", "location": "bldg", "product": "generic-device"}, http.StatusCreated)

	// The closest assignment wins, and the read says where it came from.
	eff := func(tok, path string, want int) (e effectiveScheduleOut) {
		t.Helper()
		raw := c.do(tok, http.MethodGet, path, nil, want)
		if want == http.StatusOK {
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
		}
		return e
	}
	e := eff(ownerTok, "/locations/bldg/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "campus-hours" || e.Source.Kind != "location" || e.Source.Name != "campus" || e.Source.ID == nil || *e.Source.ID != campus || e.AssignedHere {
		t.Errorf("bldg effective = %+v, want campus-hours inherited from campus", e)
	}
	e = eff(ownerTok, "/systems/sys-a/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "campus-hours" || e.Source.Name != "campus" || e.AssignedHere {
		t.Errorf("sys-a effective = %+v, want campus-hours from campus", e)
	}
	e = eff(ownerTok, "/components/comp-a/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "campus-hours" || e.Source.Name != "campus" {
		t.Errorf("comp-a effective = %+v, want campus-hours from campus", e)
	}
	e = eff(ownerTok, "/locations/spare/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "always" || e.Source.Kind != "platform" || e.Source.ID != nil || e.Source.Name != "" {
		t.Errorf("spare effective = %+v, want always from the platform", e)
	}
	e = eff(ownerTok, "/locations/campus/effective-service-schedule", http.StatusOK)
	if !e.AssignedHere || e.Source.Name != "campus" {
		t.Errorf("campus effective = %+v, want an assignment of its own", e)
	}

	// A system's own beats the place's, and removing it hands the system back.
	c.do(ownerTok, http.MethodPut, "/systems/sys-a/service-schedule", map[string]any{"service_schedule": "always"}, http.StatusOK)
	e = eff(ownerTok, "/systems/sys-a/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "always" || e.Source.Kind != "system" || e.Source.Name != "sys-a" || !e.AssignedHere || len(e.Candidates) != 3 || !e.Candidates[0].Winner {
		t.Errorf("sys-a own = %+v, want always from sys-a with three candidates", e)
	}
	c.do(ownerTok, http.MethodDelete, "/systems/sys-a/service-schedule", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/systems/sys-a/service-schedule", nil, http.StatusNotFound)

	// A reader scoped to bldg: it reads what applies to bldg, and which tier it
	// came from, but not the name or id of campus, a place it cannot open.
	e = eff(inBldg, "/locations/bldg/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "campus-hours" || e.Source.Kind != "location" || e.Source.ID != nil || e.Source.Name != "" || e.Source.Label != "" {
		t.Errorf("a reader scoped to bldg sees source %+v, want the tier only and no name", e.Source)
	}
	for _, cand := range e.Candidates {
		if cand.OwnerKind == "location" && (cand.OwnerID != nil || cand.OwnerName != "") {
			t.Errorf("a reader scoped to bldg sees candidate %+v naming a place it cannot open", cand)
		}
	}
	if raw := c.do(inBldg, http.MethodGet, "/locations/bldg/effective-service-schedule", nil, http.StatusOK); strings.Contains(string(raw), `"campus"`) {
		t.Errorf("the reply names campus: %s", raw)
	}
	eff(inBldg, "/locations/spare/effective-service-schedule", http.StatusNotFound)
	eff(inBldg, "/locations/campus/effective-service-schedule", http.StatusNotFound)

	// ...and cannot assign outside it: campus is not found, a place inside is.
	c.do(inBldg, http.MethodPut, "/locations/campus/service-schedule", map[string]any{"service_schedule": "always"}, http.StatusNotFound)
	c.do(inBldg, http.MethodPut, "/locations/spare/service-schedule", map[string]any{"service_schedule": "always"}, http.StatusNotFound)
	c.do(inBldg, http.MethodDelete, "/locations/campus/service-schedule", nil, http.StatusNotFound)
	c.do(inBldg, http.MethodPut, "/locations/bldg/service-schedule", map[string]any{"service_schedule": "always"}, http.StatusOK)
	e = eff(inBldg, "/locations/bldg/effective-service-schedule", http.StatusOK)
	if !e.AssignedHere || e.Source.Name != "bldg" || e.Source.ID == nil || *e.Source.ID != bldg {
		t.Errorf("after assigning bldg, effective = %+v, want its own, named", e)
	}
	c.do(inBldg, http.MethodDelete, "/locations/bldg/service-schedule", nil, http.StatusNoContent)
	// The platform's is install-wide authority, not a place's.
	if body := c.do(inBldg, http.MethodPut, "/platform/service-schedule", map[string]any{"service_schedule": "always"}, http.StatusForbidden); !strings.Contains(string(body), "all-scope") {
		t.Errorf("the platform refusal should say what is needed: %s", body)
	}

	// The platform is replaced, never removed, and a place with nothing nearer follows.
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPut, "/platform/service-schedule", map[string]any{"service_schedule": "campus-hours"}, http.StatusOK), &asg); err != nil || asg.ServiceSchedule.Name != "campus-hours" {
		t.Fatalf("platform assignment = %+v (%v)", asg, err)
	}
	e = eff(ownerTok, "/locations/spare/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.Name != "campus-hours" || e.Source.Kind != "platform" {
		t.Errorf("spare after a platform change = %+v", e)
	}
	c.do(ownerTok, http.MethodDelete, "/platform/service-schedule", nil, http.StatusMethodNotAllowed)

	// Changing the entry changes every place assigned it, and the catalog edit audits.
	var up scheduleOut
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPatch, "/service-schedules/local/campus-hours", map[string]any{
		"time_zone": "Asia/Tokyo", "weekly": map[string]any{"tuesday": []map[string]string{{"from": "09:00", "to": "12:00"}}}, "dates": []map[string]any{}}, http.StatusOK), &up); err != nil {
		t.Fatal(err)
	}
	if up.TimeZone != "Asia/Tokyo" || len(up.Weekly.Monday) != 0 || len(up.Dates) != 0 {
		t.Errorf("updated = %+v", up)
	}
	e = eff(ownerTok, "/locations/bldg/effective-service-schedule", http.StatusOK)
	if e.ServiceSchedule.TimeZone != "Asia/Tokyo" {
		t.Errorf("bldg effective after the edit = %+v, want Asia/Tokyo", e.ServiceSchedule)
	}
	c.do(ownerTok, http.MethodPatch, "/service-schedules/local/campus-hours", map[string]any{"time_zone": "Mars/Olympus"}, http.StatusUnprocessableEntity)
}

// mustLocation creates a location and returns its id.
func mustLocation(t *testing.T, c *apiClient, tok, name, typ, parent string) string {
	t.Helper()
	body := map[string]any{"name": name, "location_type": typ}
	if parent != "" {
		body["parent"] = parent
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/locations", body, http.StatusCreated), &out); err != nil || out.ID == "" {
		t.Fatalf("create location %s: %v", name, err)
	}
	return out.ID
}
