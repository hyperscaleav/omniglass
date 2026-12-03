package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestLocationTypesAPI drives the location_type catalog read endpoint: an owner
// lists the seeded official types in alphabetical order (by label), each
// with its label, so a form can populate a type picker (value = id, label
// = label). The 403 for a user without location_type:read is covered
// generically by TestEveryRouteIsGated.
func TestLocationTypesAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	out := c.do(ownerTok, http.MethodGet, "/location-types", nil, http.StatusOK)
	var body struct {
		LocationTypes []struct {
			ID                 string   `json:"id"`
			Name               string   `json:"name"`
			Label              string   `json:"label"`
			Icon               string   `json:"icon"`
			Official           bool     `json:"official"`
			AllowedParentTypes []string `json:"allowed_parent_types"`
		} `json:"location_types"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// The four seeded official types, in alphabetical order by label
	// (Building, Campus, Floor, Room), each labelled and official.
	want := []string{"building", "campus", "floor", "room"}
	gotIDs := make([]string, len(body.LocationTypes))
	for i, lt := range body.LocationTypes {
		gotIDs[i] = lt.Name
	}
	if len(gotIDs) != len(want) {
		t.Fatalf("location_types = %v, want %v", gotIDs, want)
	}
	for i := range want {
		if gotIDs[i] != want[i] {
			t.Fatalf("location_types order = %v, want %v", gotIDs, want)
		}
	}
	// A shipped location type is OFFICIAL on the wire since #703: the platform
	// owns the row so a release can withdraw what it ships, and an operator's
	// edit of one forks rather than writing it. This assertion is the inverted
	// twin of the one it replaced ("want non-empty label + operator-owned").
	for _, lt := range body.LocationTypes {
		if lt.Label == "" || !lt.Official {
			t.Errorf("type %q: label=%q official=%v, want non-empty label + platform-owned", lt.Name, lt.Label, lt.Official)
		}
	}
	// The icon travels the wire so the console can render each type's leading tree
	// glyph without a second lookup.
	wantIcons := map[string]string{"campus": "landmark", "building": "building", "floor": "layers", "room": "door-open"}
	for _, lt := range body.LocationTypes {
		if lt.Icon != wantIcons[lt.Name] {
			t.Errorf("type %q: icon=%q, want %q", lt.Name, lt.Icon, wantIcons[lt.Name])
		}
	}

	// allowed_parent_types travels the wire, matching the seeded hierarchy.
	wantParents := map[string][]string{
		"campus": {"root"}, "building": {"root", "campus"},
		"floor": {"building", "campus"}, "room": {"floor", "building", "campus"},
	}
	for _, lt := range body.LocationTypes {
		want := wantParents[lt.Name]
		if len(lt.AllowedParentTypes) != len(want) {
			t.Errorf("type %q: allowed_parent_types = %v, want %v", lt.Name, lt.AllowedParentTypes, want)
			continue
		}
		for i := range want {
			if lt.AllowedParentTypes[i] != want[i] {
				t.Errorf("type %q: allowed_parent_types = %v, want %v", lt.Name, lt.AllowedParentTypes, want)
			}
		}
	}
}

func TestLocationTypeCRUDAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Create a custom type (201), then it appears in the list.
	c.do(ownerTok, http.MethodPost, "/location-types",
		map[string]any{"name": "wing", "label": "Wing", "icon": "layers"}, http.StatusCreated)

	// Update it (200).
	c.do(ownerTok, http.MethodPatch, "/location-types/local/wing",
		map[string]any{"label": "West Wing"}, http.StatusOK)

	// A shipped type is editable: the fleet shapes its own place vocabulary,
	// through a fork since #703. TestLocationTypeForkAndClearAPI holds what the
	// fork does on the wire.
	c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus",
		map[string]any{"label": "Campus"}, http.StatusOK)

	// "root" is reserved: creating a type with that id is refused (422).
	c.do(ownerTok, http.MethodPost, "/location-types",
		map[string]any{"name": "root", "label": "Root"}, http.StatusUnprocessableEntity)

	// allowed_parent_types round-trips through create and update.
	c.do(ownerTok, http.MethodPost, "/location-types",
		map[string]any{"name": "annex", "label": "Annex", "allowed_parent_types": []string{"wing", "root"}}, http.StatusCreated)
	out := c.do(ownerTok, http.MethodGet, "/location-types", nil, http.StatusOK)
	var listBody struct {
		LocationTypes []struct {
			ID                 string   `json:"id"`
			Name               string   `json:"name"`
			AllowedParentTypes []string `json:"allowed_parent_types"`
		} `json:"location_types"`
	}
	if err := json.Unmarshal(out, &listBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	found := false
	for _, lt := range listBody.LocationTypes {
		if lt.Name == "annex" {
			found = true
			if len(lt.AllowedParentTypes) != 2 || lt.AllowedParentTypes[0] != "wing" || lt.AllowedParentTypes[1] != "root" {
				t.Errorf("annex allowed_parent_types = %v, want [wing root]", lt.AllowedParentTypes)
			}
		}
	}
	if !found {
		t.Fatal("annex type not in list")
	}
	c.do(ownerTok, http.MethodPatch, "/location-types/local/annex",
		map[string]any{"allowed_parent_types": []string{}}, http.StatusOK)

	// In use: place a location of type wing, delete is refused (409).
	c.do(ownerTok, http.MethodPost, "/locations",
		map[string]any{"name": "w1", "location_type": "wing"}, http.StatusCreated)
	c.do(ownerTok, http.MethodDelete, "/location-types/local/wing", nil, http.StatusConflict)

	// Remove the location, then the type deletes (204).
	c.do(ownerTok, http.MethodDelete, "/locations/w1", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodDelete, "/location-types/local/wing", nil, http.StatusNoContent)
}

// TestLocationTypeForkAndClearAPI drives the two halves of this slice as an
// operator meets them: editing a SHIPPED type on the wire (#703, which forks it
// under one unchanged id and offers `:restoreDefaults`, with the deprecated
// `:restore` as its alias), and clearing its name rule
// (#692, the explicit null under update_mask that turns location auto-naming
// back off).
func TestLocationTypeForkAndClearAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	type typeBody struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Label    string `json:"label"`
		Official bool   `json:"official"`
		Forked   bool   `json:"forked"`
		NameRule *struct {
			Stem      string `json:"stem"`
			BareFirst bool   `json:"bare_first"`
		} `json:"name_rule"`
	}
	decode := func(raw []byte) typeBody {
		t.Helper()
		var b typeBody
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return b
	}

	// Editing a shipped type answers 200 with the SAME id, marked forked: the
	// namespace never reaches the URL or the response.
	shipped := decode(c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus",
		map[string]any{"label": "Site", "name_rule": map[string]any{"stem": "site"}}, http.StatusOK))
	if shipped.Label != "Site" || !shipped.Official || !shipped.Forked {
		t.Fatalf("the forked shipped type = %+v, want Site with official and forked both true", shipped)
	}
	if shipped.NameRule == nil || shipped.NameRule.Stem != "site" {
		t.Fatalf("the rule on the forked type = %+v, want stem site", shipped.NameRule)
	}

	// An omitted key is still unchanged: only the mask clears.
	kept := decode(c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus",
		map[string]any{"label": "Site 2"}, http.StatusOK))
	if kept.NameRule == nil {
		t.Fatal("an unrelated patch cleared the rule; an omitted key means unchanged")
	}

	// The mask plus no rule is the clear, and it is the ONLY spelling of it.
	cleared := decode(c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus",
		map[string]any{"update_mask": []string{"name_rule"}}, http.StatusOK))
	if cleared.NameRule != nil {
		t.Fatalf("the rule after a masked clear = %+v, want absent (operator-named)", cleared.NameRule)
	}
	if cleared.Label != "Site 2" {
		t.Fatalf("the masked clear also wrote label (%q); a mask writes exactly what it names", cleared.Label)
	}

	// A mask naming a field this resource does not patch is a 422 naming it,
	// never a silent no-op (ADR-0091).
	c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus",
		map[string]any{"update_mask": []string{"official"}}, http.StatusUnprocessableEntity)

	// A viewer holds location_type:read but not :update, so cannot discard the fork.
	viewerTok := userWithGrants(t, ctx, dsn, "lt-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	c.do(viewerTok, http.MethodPost, "/location-types/builtin/campus:restoreDefaults", nil, http.StatusForbidden)
	c.do(viewerTok, http.MethodPost, "/location-types/builtin/campus:restore", nil, http.StatusForbidden)

	// :restoreDefaults discards the whole fork, rule included.
	restored := decode(c.do(ownerTok, http.MethodPost, "/location-types/builtin/campus:restoreDefaults", nil, http.StatusOK))
	if restored.Label != "Campus" || restored.Forked || restored.ID != shipped.ID {
		t.Fatalf("the restored type = %+v, want the shipped Campus under the same id, unforked", restored)
	}
	// Nothing left to discard is a 409 rather than a silent success.
	c.do(ownerTok, http.MethodPost, "/location-types/builtin/campus:restoreDefaults", nil, http.StatusConflict)
	c.do(ownerTok, http.MethodPost, "/location-types/local/no-such-type:restoreDefaults", nil, http.StatusNotFound)

	// The released :restore is a deprecated alias of :restoreDefaults: fork
	// again, and the alias discards it the same way.
	c.do(ownerTok, http.MethodPatch, "/location-types/builtin/campus", map[string]any{"label": "Alias Site"}, http.StatusOK)
	aliased := decode(c.do(ownerTok, http.MethodPost, "/location-types/builtin/campus:restore", nil, http.StatusOK))
	if aliased.Label != "Campus" || aliased.Forked {
		t.Fatalf("restored through the alias = %+v, want the shipped Campus unforked", aliased)
	}
	c.do(ownerTok, http.MethodPost, "/location-types/builtin/campus:restore", nil, http.StatusConflict)

	// Both routes audit the same way: one restore row per discarded fork.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var restores int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'location_type' and resource_id = $1 and verb = 'restore'`, shipped.ID).Scan(&restores); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if restores != 2 {
		t.Fatalf("restore audit rows = %d, want 2 (one from :restoreDefaults, one from the alias)", restores)
	}

	// The same clear on an operator's OWN type is a plain write of null, and
	// reads the same from here: two paths, one operator-visible behavior.
	c.do(ownerTok, http.MethodPost, "/location-types",
		map[string]any{"name": "deck", "label": "Deck", "name_rule": map[string]any{"stem": ""}}, http.StatusCreated)
	own := decode(c.do(ownerTok, http.MethodPatch, "/location-types/local/deck",
		map[string]any{"update_mask": []string{"name_rule"}}, http.StatusOK))
	if own.NameRule != nil || own.Official || own.Forked {
		t.Fatalf("the operator's own type after a masked clear = %+v, want no rule and neither flag", own)
	}
}
