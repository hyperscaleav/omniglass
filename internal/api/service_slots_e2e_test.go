package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A slot asks for a service the way it asks for a display: by the component
// type it accepts (#3756). A slot that accepts UCC Service takes a UCC platform
// and refuses a recording service, naming what the service is and what the
// slot takes, by the names a person sees. A slot that accepts the whole Service group takes either, and
// neither the generic service nor a display.
func TestASlotAcceptsAKindOfServiceAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	for name, componentType := range map[string]string{
		"ucc": "ucc-service", "recording": "recording-service", "booking": "booking-service",
		"desk": "generic-service", "wall": "display",
	} {
		product := storagetest.MintProduct(t, ctx, gw, componentType).Name
		c.do(tok, http.MethodPost, "/components", map[string]any{"name": name, "product": product}, http.StatusCreated)
	}

	// Each slot, and what may fill it. A system of its own for each pair, since
	// a component fills one slot per system.
	kinds := []struct {
		accepts string
		takes   []string
		wants   string            // the accepted type, as the refusal says it
		refuses map[string]string // component, and the type its refusal names
	}{
		{"ucc-service", []string{"ucc"}, "a UCC Service", map[string]string{"recording": "Recording Service", "booking": "Booking Service", "desk": "Generic Service"}},
		{"booking-service", []string{"booking"}, "a Booking Service", map[string]string{"ucc": "UCC Service"}},
		{"recording-service", []string{"recording"}, "a Recording Service", map[string]string{"ucc": "UCC Service"}},
		{"service", []string{"ucc", "booking", "recording"}, "a Service", map[string]string{"desk": "Generic Service", "wall": "Display"}},
	}
	for _, k := range kinds {
		system := "needs-" + k.accepts
		c.do(tok, http.MethodPost, "/systems", map[string]any{"name": system}, http.StatusCreated)
		c.do(tok, http.MethodPatch, "/systems/"+system+"/slots/platform", map[string]any{
			"label": "Platform", "accepted_types": []string{k.accepts},
		}, http.StatusOK)
		for component, is := range k.refuses {
			body := string(c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusUnprocessableEntity))
			if want := is + " can't fill Platform, which takes " + k.wants; !strings.Contains(body, want) {
				t.Errorf("a %s slot refused %s with %s, want it to say %s", k.accepts, component, body, want)
			}
		}
		for _, component := range k.takes {
			c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusNoContent)
		}
	}

	// A component labelled for what it is called says what it is as well, and
	// so does one of the right type that is not a product the slot pins.
	c.do(tok, http.MethodPatch, "/components/recording", map[string]any{"label": "Lecture Capture"}, http.StatusOK)
	if body := string(c.do(tok, http.MethodPut, "/systems/needs-ucc-service/slots/platform/assignments/recording", nil, http.StatusUnprocessableEntity)); !strings.Contains(body, "Lecture Capture (Recording Service) can't fill Platform, which takes a UCC Service") {
		t.Errorf("the refusal reads %s", body)
	}
	pinned := storagetest.MintProduct(t, ctx, gw, "ucc-service")
	c.do(tok, http.MethodPatch, "/systems/needs-ucc-service/slots/pinned", map[string]any{
		"label": "Pinned", "accepted_types": []string{"ucc-service"}, "pinned_products": []string{pinned.Name},
	}, http.StatusOK)
	other := storagetest.MintProduct(t, ctx, gw, "ucc-service")
	c.do(tok, http.MethodPost, "/components", map[string]any{"name": "other", "label": "Spare", "product": other.Name}, http.StatusCreated)
	if body := string(c.do(tok, http.MethodPut, "/systems/needs-ucc-service/slots/pinned/assignments/other", nil, http.StatusUnprocessableEntity)); !strings.Contains(body, "Spare ("+other.Label+") can't fill Pinned, which takes only "+pinned.Label) {
		t.Errorf("the pinned refusal reads %s", body)
	}
}

// One approval links a UCC platform to a system and fills its slot, and the row
// names the slot. The platform stays out of the system: someone who may read the
// system alone sees what it is called and can't open it. A platform with no link
// is refused a slot, and its delete says how many slots it leaves empty (#3756).
func TestAPlatformFillsASlotByItsLinkAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f.c.do(f.owner, http.MethodPost, "/drivers", map[string]any{"name": "rooms", "label": "Rooms", "spec": map[string]any{
		"version": 1, "provides": []map[string]any{{"type": "manages", "instances": "records", "for": "system", "expect_every": "5m",
			"record_key": map[string]any{"key": "ucc-room-id"}, "match": []string{`any(members, #["ucc-room-id"] == record["ucc-room-id"])`}}}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "ucc", "label": "UCC", "kind": "service", "component_type": "ucc-service", "driver_id": "rooms"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "platform", "label": "UCC Platform", "product": "ucc"}, http.StatusCreated)
	platform := entityID(t, f.c, f.owner, "/components", "platform")
	f.c.do(f.owner, http.MethodPut, "/systems/room-a/members/panel-1", nil, http.StatusNoContent)
	all := scope.Set{All: true}
	_, err := f.gw.SetProperty(f.ctx, "", "component", f.ids["panel-1"], "ucc-room-id", "", json.RawMessage(`"R-A"`), all, all)
	must(err)
	for _, s := range []string{"room-a", "room-b"} {
		f.c.do(f.owner, http.MethodPatch, "/systems/"+s+"/slots/meetings", map[string]any{"label": "Meeting service", "accepted_types": []string{"ucc-service"}}, http.StatusOK)
	}

	refused := string(f.c.do(f.owner, http.MethodPut, "/systems/room-b/slots/meetings/assignments/platform", nil, http.StatusConflict))
	if want := "UCC Platform can't fill Meeting service: it has no record linked to this system"; !strings.Contains(refused, want) {
		t.Errorf("a platform with no link is refused with %s, want %q", refused, want)
	}

	// Nor is one made with a new system: there would be a platform per system.
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "served", "label": "Served"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/served/slots/meetings", map[string]any{"accepted_types": []string{"ucc-service"}}, http.StatusOK)
	made := string(f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "new", "standard_id": "served", "slots": map[string]any{"meetings": map[string]any{"product": "ucc"}}}, http.StatusUnprocessableEntity))
	if !strings.Contains(made, "ucc is a service, which fills a slot through its link to the system") {
		t.Errorf("a new system given a service for a slot is refused with %s", made)
	}

	now := time.Now()
	_, err = f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "rooms-1", Writer: storage.PushWriter(),
		Records:   []storage.ServiceRecordWrite{{ServiceID: platform, Key: "ucc-room-id", Value: "R-A", Fields: map[string]string{"ucc-room-id": "R-A"}}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: platform, Key: "ucc-room-id", Value: "R-A", Count: 1, FirstAt: now, LastAt: now}}})
	must(err)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	var list struct {
		Approvals []struct {
			ID      string `json:"id"`
			Choices []struct {
				Name string `json:"name"`
				Slot *struct {
					Name  string `json:"name"`
					Label string `json:"label"`
				} `json:"slot"`
			} `json:"choices"`
		} `json:"approvals"`
	}
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/approvals", nil, http.StatusOK), &list))
	if len(list.Approvals) != 1 || len(list.Approvals[0].Choices) != 1 || list.Approvals[0].Choices[0].Slot == nil || list.Approvals[0].Choices[0].Slot.Label != "Meeting service" {
		t.Fatalf("what waits = %+v, want room-a and its Meeting service", list.Approvals)
	}
	var done approvalResults
	must(json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/approvals:approve", map[string]any{"items": []map[string]any{{"id": list.Approvals[0].ID}}}, http.StatusOK), &done))
	if len(done.Results) != 1 || done.Results[0].Outcome != "approved" {
		t.Fatalf("approving: %+v", done.Results)
	}

	type slotWire struct {
		AssignedTo []string `json:"assigned_to"`
		Services   []struct {
			Label    string `json:"component_label"`
			ID       string `json:"component_id"`
			Presence string `json:"presence"`
		} `json:"services"`
		Assigned int `json:"assigned"`
		Hidden   int `json:"hidden"`
	}
	read := func(tok, path string) slotWire {
		t.Helper()
		var w struct {
			Slots []slotWire `json:"slots"`
		}
		must(json.Unmarshal(f.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &w))
		if len(w.Slots) != 1 {
			t.Fatalf("%s: %+v, want one slot", path, w.Slots)
		}
		return w.Slots[0]
	}
	// It fills the slot once the platform reports the record.
	if s := read(f.owner, "/systems/room-a/slots"); s.Assigned != 0 || len(s.Services) != 1 || s.Services[0].Presence != "never_reported" {
		t.Errorf("before the platform reports, the slot reads %+v", s)
	}
	_, err = f.gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{platform: {{Key: "ucc-room-id", Value: "R-A"}}})
	must(err)
	if s := read(f.owner, "/systems/room-a/slots"); s.Assigned != 1 || len(s.AssignedTo) != 1 || s.AssignedTo[0] != "platform" || len(s.Services) != 1 || s.Services[0].ID != platform {
		t.Errorf("the owner reads the slot as %+v", s)
	}
	inRoom := f.user("room-viewer", grant{role: "viewer", scopeKind: "system", scopeID: f.ids["room-a"]})
	f.c.do(inRoom, http.MethodGet, "/components/platform", nil, http.StatusNotFound)
	for _, path := range []string{"/systems/room-a/slots", "/systems/room-a/health"} {
		if s := read(inRoom, path); len(s.AssignedTo) != 0 || len(s.Services) != 1 || s.Services[0].Label != "UCC Platform" || s.Services[0].Presence != "live" || s.Services[0].ID != "" || s.Hidden != 0 {
			t.Errorf("someone with the system alone reads %s as %+v, want the platform's name", path, s)
		}
		if body := string(f.c.do(inRoom, http.MethodGet, path, nil, http.StatusOK)); strings.Contains(body, platform) {
			t.Errorf("%s gives away the platform's id: %s", path, body)
		}
	}
	var members struct {
		Members []struct {
			Name string `json:"component"`
		} `json:"members"`
	}
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/room-a/members", nil, http.StatusOK), &members))
	if len(members.Members) != 1 || members.Members[0].Name != "panel-1" {
		t.Errorf("room-a has members %+v, want its panel alone", members.Members)
	}

	// Once the platform no longer lists the room, the room's alarm names it, on
	// every read of the alarm, in the same way.
	_, err = f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "rooms-2", Groups: []storage.IngestGroup{{
		Writer: storage.OutpostWriter(platform, "ep"), RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: []string{}}}}})
	must(err)
	_, err = f.gw.CalcTick(f.ctx)
	must(err)
	for _, path := range []string{"/systems/room-a/health", "/systems/room-a/alarms", "/alarms"} {
		for who, id := range map[string]string{f.owner: platform, inRoom: ""} {
			var w struct {
				Alarms []struct {
					Slots []struct {
						Component string `json:"component"`
						Label     string `json:"component_label"`
						ID        string `json:"component_id"`
					} `json:"slots"`
				} `json:"alarms"`
			}
			body := f.c.do(who, http.MethodGet, path, nil, http.StatusOK)
			must(json.Unmarshal(body, &w))
			found := false
			for _, a := range w.Alarms {
				for _, s := range a.Slots {
					found = found || s.Component == "platform" && s.Label == "UCC Platform" && s.ID == id
				}
			}
			if !found || id == "" && strings.Contains(string(body), platform) {
				t.Errorf("%s (platform readable: %v) = %s, want an alarm that names UCC Platform", path, id != "", body)
			}
		}
	}

	var preview struct {
		Empty int `json:"systems_with_empty_slot"`
	}
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/platform:previewDelete", nil, http.StatusOK), &preview))
	if preview.Empty != 1 {
		t.Errorf("the preview counts %d systems with an empty slot, want 1", preview.Empty)
	}
	f.c.do(f.owner, http.MethodDelete, "/components/platform", nil, http.StatusNoContent)
	if s := read(f.owner, "/systems/room-a/slots"); s.Assigned != 0 {
		t.Errorf("the slot after the delete: %+v, want it empty", s)
	}
}
