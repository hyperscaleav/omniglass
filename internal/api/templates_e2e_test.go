package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// TestTemplatesAPI drives the catalog reads over HTTP as a viewer, on a lab:
// the list is the lab's catalog (the shipped templates and the lab's own,
// ADR-3250) by kind, one template reads whole, and an unknown
// name is a 404. Nothing a template describes is a row.
func TestTemplatesAPI(t *testing.T) {
	t.Parallel()
	dsn := labSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	_ = bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithLab(true)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	viewer := userWithGrants(t, ctx, dsn, "tmpl-viewer", []grant{{role: "viewer", scopeKind: "all"}})

	type body struct {
		Kind     string `json:"kind"`
		Name     string `json:"name"`
		Standard *struct {
			Parent string `json:"parent"`
			Slots  []struct {
				Name   string `json:"name"`
				Quorum int    `json:"quorum"`
			} `json:"slots"`
			Metrics []struct {
				Name string `json:"name"`
			} `json:"metrics"`
		} `json:"standard"`
	}
	var all struct {
		Templates []body `json:"templates"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/templates", nil, http.StatusOK), &all); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if got, want := len(all.Templates), len(labcatalog.Templates().List("")); got != want {
		t.Fatalf("listed %d templates, want the catalog's %d", got, want)
	}

	var stds struct {
		Templates []body `json:"templates"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/templates?kind=standard_template", nil, http.StatusOK), &stds); err != nil {
		t.Fatalf("decode filtered: %v", err)
	}
	if len(stds.Templates) != len(labcatalog.Templates().List(template.KindStandard)) {
		t.Fatalf("kind filter listed %d, want %d", len(stds.Templates), len(labcatalog.Templates().List(template.KindStandard)))
	}
	for _, tm := range stds.Templates {
		if tm.Kind != string(template.KindStandard) || tm.Standard == nil {
			t.Fatalf("kind filter let through %s (%s)", tm.Name, tm.Kind)
		}
	}
	c.do(viewer, http.MethodGet, "/templates?kind=room_template", nil, http.StatusUnprocessableEntity)
	// The retired system_template and component_template kinds are still
	// accepted, for released clients, and list nothing (ADR-3287).
	var retired struct {
		Templates []body `json:"templates"`
	}
	for _, kind := range []string{"system_template", "component_template"} {
		if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/templates?kind="+kind, nil, http.StatusOK), &retired); err != nil || len(retired.Templates) != 0 {
			t.Fatalf("kind=%s = %+v (%v), want an empty list", kind, retired.Templates, err)
		}
	}

	var one body
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/templates/mr55", nil, http.StatusOK), &one); err != nil {
		t.Fatalf("decode one: %v", err)
	}
	if one.Standard == nil || one.Standard.Parent != "meeting-room" || len(one.Standard.Slots) == 0 || len(one.Standard.Metrics) == 0 {
		t.Fatalf("mr55 = %+v, want a variant of meeting-room with slots and a metric contract", one)
	}
	for _, r := range one.Standard.Slots {
		if r.Quorum < 1 {
			t.Errorf("slot %s reads quorum %d, want the floor of one", r.Name, r.Quorum)
		}
	}
	c.do(viewer, http.MethodGet, "/templates/no-such-template", nil, http.StatusNotFound)
}

// TestCreateStandardFromTemplateAPI drives POST /standards:createFromTemplate: a viewer is refused and
// nothing is written, an admin forks a template into a standard of their own
// with one audit row naming the template, the same name again is a 409, a
// second name forks an independent standard, a variant whose parent is not
// held is a 422 naming the template to fork first, and an unknown template is
// a 404. A fresh install holds no standard until one is forked.
func TestCreateStandardFromTemplateAPI(t *testing.T) {
	t.Parallel()
	dsn := labSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithLab(true)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	viewer := userWithGrants(t, ctx, dsn, "fork-viewer", []grant{{role: "viewer", scopeKind: "all"}})

	type std struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Label    string `json:"label"`
		Official bool   `json:"official"`
		Parent   string `json:"parent_standard"`
	}
	var list struct {
		Standards []std `json:"standards"`
	}
	count := func() int {
		t.Helper()
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/standards", nil, http.StatusOK), &list); err != nil {
			t.Fatalf("decode standards: %v", err)
		}
		return len(list.Standards)
	}
	if n := count(); n != 0 {
		t.Fatalf("a fresh install holds %d standards, want none", n)
	}

	c.do(viewer, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "meeting-room"}, http.StatusForbidden)
	if n := count(); n != 0 {
		t.Fatalf("a refused fork wrote %d standards", n)
	}

	var forked std
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "meeting-room"}, http.StatusCreated), &forked); err != nil {
		t.Fatalf("decode fork: %v", err)
	}
	if forked.Name != "meeting-room" || forked.Official {
		t.Fatalf("forked = %+v, want an operator-owned meeting-room", forked)
	}
	var audit struct {
		Events []struct {
			ResourceID string          `json:"resource_id"`
			New        json.RawMessage `json:"new"`
		} `json:"events"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/audit-log?resource=standard&verb=create", nil, http.StatusOK), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if len(audit.Events) != 1 || audit.Events[0].ResourceID != forked.ID || !strings.Contains(string(audit.Events[0].New), `"from_template":"meeting-room"`) {
		t.Fatalf("fork audit = %+v, want one row naming the template", audit.Events)
	}

	c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "meeting-room"}, http.StatusConflict)
	var second std
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/standards:createFromTemplate",
		map[string]any{"template": "meeting-room", "name": "hq-meeting", "label": "HQ Meeting"}, http.StatusCreated), &second); err != nil {
		t.Fatalf("decode second fork: %v", err)
	}
	if second.ID == forked.ID || second.Label != "HQ Meeting" {
		t.Fatalf("second fork = %+v, want an independent standard", second)
	}

	detail := string(c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "ds55"}, http.StatusUnprocessableEntity))
	if !strings.Contains(detail, "create a standard from digital-sign first") {
		t.Fatalf("variant refusal = %s, want it to name the template to fork first", detail)
	}
	var variant std
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/standards:createFromTemplate",
		map[string]any{"template": "mr55", "parent": "hq-meeting"}, http.StatusCreated), &variant); err != nil {
		t.Fatalf("decode variant: %v", err)
	}
	if variant.Parent != "hq-meeting" {
		t.Fatalf("variant parent = %q, want the one named", variant.Parent)
	}
	c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "mr55-system"}, http.StatusNotFound)
	c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "boardroom"}, http.StatusNotFound)
	if n := count(); n != 3 {
		t.Fatalf("after the forks: %d standards, want 3", n)
	}
}

// A server that is not a lab offers the shipped catalog alone (ADR-3250): no
// template names a lab product, a lab template reads and creates as absent,
// and every standard template it lists creates on the boot seed alone. A lab
// server over the same database offers the lab's beside them.
func TestANonLabServerOffersNoLabTemplate(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	var all struct {
		Templates []template.Template `json:"templates"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/templates", nil, http.StatusOK), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Templates) == 0 {
		t.Fatal("a non-lab server offers no template at all")
	}
	for _, tm := range all.Templates {
		raw, _ := json.Marshal(tm)
		for _, p := range labcatalog.Products() {
			if strings.Contains(string(raw), `"`+p.Name+`"`) {
				t.Errorf("a non-lab server offers %s, which names the lab's %s", tm.Name, p.Name)
			}
		}
		if tm.Kind == template.KindStandard {
			c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": tm.Name}, http.StatusCreated)
		}
	}
	c.do(owner, http.MethodGet, "/templates/mr55", nil, http.StatusNotFound)
	c.do(owner, http.MethodGet, "/templates/meeting-floor", nil, http.StatusNotFound)
	c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "ds55"}, http.StatusNotFound)

	labSrv := httptest.NewServer(api.NewHandler(gw, api.WithLab(true)))
	defer labSrv.Close()
	lc := &apiClient{t: t, ctx: ctx, base: labSrv.URL}
	lc.do(owner, http.MethodGet, "/templates/meeting-floor", nil, http.StatusOK)
}

// Every install ships the Simple Meeting Room standard template (#3284): a
// server that is not a lab lists it, and creating a standard from it on the
// boot seed alone lands its display and video bar slots, each accepting its
// component type, with no product pinned.
func TestANonLabServerCreatesTheSimpleMeetingRoomStandard(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	var list struct {
		Templates []template.Template `json:"templates"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/templates?kind=standard_template", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tm := range list.Templates {
		names = append(names, tm.Name)
	}
	if !slices.Contains(names, "simple-meeting-room") {
		t.Fatalf("a non-lab server lists standard templates %v, without simple-meeting-room", names)
	}

	c.do(owner, http.MethodPost, "/standards:createFromTemplate", map[string]any{"template": "simple-meeting-room"}, http.StatusCreated)
	var slots struct {
		Slots []struct {
			Name           string   `json:"name"`
			AcceptedTypes  []string `json:"accepted_types"`
			PinnedProducts []string `json:"pinned_products"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/standards/local/simple-meeting-room/slots", nil, http.StatusOK), &slots); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range slots.Slots {
		got[r.Name] = strings.Join(r.AcceptedTypes, ",")
		if len(r.PinnedProducts) != 0 {
			t.Errorf("slot %s pins %v, want no product pinned", r.Name, r.PinnedProducts)
		}
	}
	if len(got) != 2 || got["display"] != "display" || got["video-bar"] != "video-bar" {
		t.Fatalf("slots = %v, want display accepting display and video-bar accepting video-bar", got)
	}
}
