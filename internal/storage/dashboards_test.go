package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestDashboards proves a dashboard round trips through Postgres: created,
// read by name and by uuid, listed without its document, edited under its row
// lock, deleted, and every write audited. A write needs an all-scope grant,
// and a shipped dashboard is read-only.
func TestDashboards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	all, none := scope.Set{All: true}, scope.Set{}
	spec := storage.DashboardSpec{Name: "health", Label: "Health", Description: "How things are", SchemaVersion: 1,
		TemplateRef: json.RawMessage(`{"name": "system-health", "version": "1"}`),
		Variables:   json.RawMessage(`[{"name": "system", "kind": "system"}]`),
		Widgets:     json.RawMessage(`[{"id": "a", "type": "chart"}]`)}

	if _, err := gw.CreateDashboard(ctx, "", spec, none); !errors.Is(err, storage.ErrDashboardForbidden) {
		t.Fatalf("create without an all-scope grant: %v, want ErrDashboardForbidden", err)
	}
	made, err := gw.CreateDashboard(ctx, "", spec, all)
	if err != nil {
		t.Fatal(err)
	}
	if made.ID == "" || made.Official || made.SchemaVersion != 1 || made.Revision != 1 {
		t.Fatalf("created %+v", made)
	}
	if _, err := gw.CreateDashboard(ctx, "", spec, all); !errors.Is(err, storage.ErrDashboardExists) {
		t.Fatalf("create a taken name: %v, want ErrDashboardExists", err)
	}
	bare, err := gw.CreateDashboard(ctx, "", storage.DashboardSpec{Name: "bare", SchemaVersion: 1}, all)
	if err != nil {
		t.Fatal(err)
	}
	if bare.TemplateRef != nil || string(bare.Variables) != "[]" || string(bare.Widgets) != "[]" {
		t.Fatalf("an empty dashboard stored %s %s %s, want no template_ref and two empty lists", bare.TemplateRef, bare.Variables, bare.Widgets)
	}

	for _, ref := range []string{"health", made.ID} {
		got, err := gw.GetDashboard(ctx, ref)
		if err != nil {
			t.Fatalf("get %s: %v", ref, err)
		}
		if got.ID != made.ID || got.Label != "Health" || string(got.Widgets) != string(made.Widgets) || string(got.TemplateRef) != string(made.TemplateRef) {
			t.Fatalf("get %s = %+v, want what was created", ref, got)
		}
	}
	if _, err := gw.GetDashboard(ctx, "nope"); !errors.Is(err, storage.ErrDashboardNotFound) {
		t.Fatalf("get an unknown name: %v, want ErrDashboardNotFound", err)
	}
	list, err := gw.ListDashboards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "bare" || list[1].Name != "health" || list[1].Widgets != nil {
		t.Fatalf("list = %+v, want both by name with no document read", list)
	}

	edit := func(d *storage.Dashboard) error {
		d.Label, d.Widgets = "", json.RawMessage(`[]`)
		return nil
	}
	if _, err := gw.UpdateDashboard(ctx, "", "health", none, edit); !errors.Is(err, storage.ErrDashboardForbidden) {
		t.Fatalf("update without an all-scope grant: %v, want ErrDashboardForbidden", err)
	}
	after, err := gw.UpdateDashboard(ctx, "", "health", all, edit)
	if err != nil {
		t.Fatal(err)
	}
	if after.Label != "" || string(after.Widgets) != "[]" || string(after.Variables) != string(made.Variables) || !after.UpdatedAt.After(made.UpdatedAt) || after.Revision != 2 {
		t.Fatalf("after the edit: %+v", after)
	}
	refused := errors.New("refused")
	if _, err := gw.UpdateDashboard(ctx, "", "health", all, func(d *storage.Dashboard) error {
		d.Description = "never stored"
		return refused
	}); !errors.Is(err, refused) {
		t.Fatalf("an edit that refuses: %v, want its own error", err)
	}
	if got, _ := gw.GetDashboard(ctx, "health"); got.Description != "How things are" || got.Revision != 2 {
		t.Fatalf("a refused edit was stored: %+v", got)
	}

	if _, err := conn.Exec(ctx, `insert into dashboard (namespace, name, schema_version, official) values ('builtin', 'shipped', 1, true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.UpdateDashboard(ctx, "", "shipped", all, edit); !errors.Is(err, storage.ErrDashboardOfficial) {
		t.Fatalf("update a shipped dashboard: %v, want ErrDashboardOfficial", err)
	}
	if err := gw.DeleteDashboard(ctx, "", "shipped", all); !errors.Is(err, storage.ErrDashboardOfficial) {
		t.Fatalf("delete a shipped dashboard: %v, want ErrDashboardOfficial", err)
	}

	if err := gw.DeleteDashboard(ctx, "", "health", none); !errors.Is(err, storage.ErrDashboardForbidden) {
		t.Fatalf("delete without an all-scope grant: %v, want ErrDashboardForbidden", err)
	}
	if err := gw.DeleteDashboard(ctx, "", "health", all); err != nil {
		t.Fatal(err)
	}
	if err := gw.DeleteDashboard(ctx, "", "health", all); !errors.Is(err, storage.ErrDashboardNotFound) {
		t.Fatalf("delete it again: %v, want ErrDashboardNotFound", err)
	}

	rows, err := conn.Query(ctx, `select verb from audit_log where resource = 'dashboard' and resource_id = $1 order by ts, id`, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	verbs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(verbs) != 3 || verbs[0] != "create" || verbs[1] != "update" || verbs[2] != "delete" {
		t.Fatalf("audited %v, want one create, one update, one delete", verbs)
	}
}
