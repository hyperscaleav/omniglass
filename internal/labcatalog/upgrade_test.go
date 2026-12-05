package labcatalog_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// The upgrade (ADR-3250): an install an earlier release's boot seed planted
// the lab's catalog in holds it as builtin rows. The one-time backfill takes
// every one out of builtin: one nothing of the operator's names goes, one the
// operator's data names stays as local, keeping its uuid, so nothing dangles.

const labCatalogLocalVersion = "20261205175631"

func labCatalogLocalUpSQL(t *testing.T) string {
	t.Helper()
	raw, err := db.FS.ReadFile("migrations/" + labCatalogLocalVersion + "_lab_catalog_local.sql")
	if err != nil {
		t.Fatalf("read the lab catalog migration: %v", err)
	}
	up, _, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the lab catalog migration has no '-- migrate:down' marker")
	}
	return strings.TrimPrefix(up, "-- migrate:up")
}

// plantAsBuiltin writes the lab's catalog the way the boot seed did before
// this release: builtin, official rows through the seed's unaudited upserts,
// each contract line resolved in builtin.
func plantAsBuiltin(t *testing.T, gw storage.Gateway) {
	t.Helper()
	ctx := context.Background()
	for _, v := range labcatalog.Vendors() {
		if err := gw.UpsertVendor(ctx, storage.Vendor{Name: v.Name, Official: true, Label: v.Label, Kind: v.Kind, Website: v.Website}); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range labcatalog.Drivers() {
		spec, err := json.Marshal(d.Spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := gw.UpsertDriver(ctx, storage.Driver{Name: d.Name, Official: true, Label: d.Label, Version: d.Version, Spec: spec}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range labcatalog.Products() {
		ref := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		if err := gw.UpsertProduct(ctx, storage.Product{Name: p.Name, Official: true, Label: p.Label,
			VendorID: ref(p.Vendor), DriverID: ref(p.Driver), Kind: p.Kind, ComponentType: p.ComponentType}); err != nil {
			t.Fatal(err)
		}
		for _, line := range p.Properties {
			var def json.RawMessage
			if line.Default != "" {
				def = json.RawMessage(line.Default)
			}
			if err := gw.UpsertProductProperty(ctx, p.Name, storage.ProductPropertySpec{
				PropertyTypeName: line.Name, DefaultValue: def, Required: line.Required, ResolveIn: storage.NamespaceBuiltin,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// idOf is the uuid of the row of that name in that namespace, "" for none.
func idOf(t *testing.T, conn *pgx.Conn, catalog, namespace, name string) string {
	t.Helper()
	var id string
	err := conn.QueryRow(context.Background(), `select id::text from `+catalog+` where namespace = $1 and name = $2`, namespace, name).Scan(&id)
	if err == pgx.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAnUpgradedInstallKeepsNoLabRowBuiltinAndWhatItUsesLocal(t *testing.T) {
	t.Parallel()
	gw, conn := bootSeeded(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	plantAsBuiltin(t, gw)

	// The operator's data on the planted rows: a video bar in service, the
	// sized meeting room standard pinning its 55-inch display, a panel
	// collected through its control driver, and a product of their own made
	// by a lab vendor and collected by a lab driver.
	bar, product := "bar-1", "kestrel-vroom"
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: bar, ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"meeting-room", "mr55"} {
		if _, err := template.CreateStandardFromTemplate(ctx, gw, template.Shipped(), "", name, template.StandardOptions{}); err != nil {
			t.Fatalf("standard %s: %v", name, err)
		}
	}
	panel, drv, outpost := "panel-1", "newtron-panel-nvp", "edge-1"
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: panel}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &panel, Outpost: &outpost,
		Inputs: map[string]string{"host": "192.0.2.61"}, SecretRead: all, SecretBind: all, CanAdmin: true,
	}, all); err != nil {
		t.Fatal(err)
	}
	vendor, amp := "polaris", "polaris-amp-snmp"
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "own-amp", Label: "Our amp", VendorID: &vendor, DriverID: &amp, ComponentType: "amplifier"}); err != nil {
		t.Fatal(err)
	}

	// A local row already holding a lab name (an operator's own, from
	// before the platform shipped it), beside the builtin one a component
	// of the operator's is of.
	mic := "lyra-hx-1"
	if _, err := conn.Exec(ctx, `set session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into product (namespace, name, label, kind, component_type_id, official)
		select 'local', name, 'Our HX-1', kind, component_type_id, false from product where namespace = 'builtin' and name = $1`, mic); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `set session_replication_role = default`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into component (name, product_id) select 'mic-1', id from product where namespace = 'builtin' and name = $1`, mic); err != nil {
		t.Fatalf("a component of the builtin %s: %v", mic, err)
	}
	localMic := idOf(t, conn, "product", "local", mic)

	kept := map[string][]string{
		"product": {"kestrel-vroom", "boreal-edge-55"},
		"driver":  {"kestrel-api", "boreal-edge-snmp", "newtron-panel-nvp", "polaris-amp-snmp"},
		"vendor":  {"kestrel", "boreal", "polaris"},
	}
	ids := map[string]string{}
	for catalog, names := range kept {
		for _, n := range names {
			if ids[catalog+"/"+n] = idOf(t, conn, catalog, "builtin", n); ids[catalog+"/"+n] == "" {
				t.Fatalf("the planted install holds no builtin %s %s", catalog, n)
			}
		}
	}

	if _, err := conn.Exec(ctx, labCatalogLocalUpSQL(t)); err != nil {
		t.Fatalf("apply the lab catalog backfill: %v", err)
	}

	after := labRows(t, conn)
	for _, r := range after {
		if r.Namespace == storage.NamespaceBuiltin {
			t.Errorf("%s %s is still builtin after the upgrade", r.Catalog, r.Name)
		}
	}
	for catalog, names := range kept {
		for _, n := range names {
			if got := idOf(t, conn, catalog, "local", n); got != ids[catalog+"/"+n] {
				t.Errorf("%s %s is local %q after the upgrade, want the same row moved (%s)", catalog, n, got, ids[catalog+"/"+n])
			}
		}
	}
	// What nothing named is gone.
	for _, gone := range [][2]string{{"product", "gantry-poe-8"}, {"product", "lyra-gn-12"}, {"driver", "ferrite-pdu-api"}, {"vendor", "gantry"},
		// A driver in use keeps no vendor: a vendor stays only for a product.
		{"vendor", "newtron"}} {
		if slices.ContainsFunc(after, func(r labRow) bool { return r.Catalog == gone[0] && r.Name == gone[1] }) {
			t.Errorf("%s %s survived the upgrade, though nothing of the operator's names it", gone[0], gone[1])
		}
	}
	// The operator's rows still name what they named.
	var barProduct, panelDriver, ownVendor, ownDriver, micProduct string
	for q, into := range map[string]*string{
		`select p.name from component c join product p on p.id = c.product_id where c.name = 'bar-1'`:                                       &barProduct,
		`select d.name from endpoint e join driver d on d.id = e.driver_id join component c on c.id = e.component where c.name = 'panel-1'`: &panelDriver,
		`select v.name from product p join vendor v on v.id = p.vendor_id where p.name = 'own-amp'`:                                         &ownVendor,
		`select d.name from product p join driver d on d.id = p.driver_id where p.name = 'own-amp'`:                                         &ownDriver,
		`select c.product_id::text from component c where c.name = 'mic-1'`:                                                                 &micProduct,
	} {
		if err := conn.QueryRow(ctx, q).Scan(into); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if barProduct != "kestrel-vroom" || panelDriver != "newtron-panel-nvp" || ownVendor != "polaris" || ownDriver != "polaris-amp-snmp" {
		t.Errorf("after the upgrade bar-1 is of %q, panel-1 collected by %q, own-amp made by %q collected by %q", barProduct, panelDriver, ownVendor, ownDriver)
	}
	if micProduct != localMic {
		t.Errorf("mic-1 is of product %s after the upgrade, want the local %s its name already resolved to (%s)", micProduct, mic, localMic)
	}
	var pins int
	if err := conn.QueryRow(ctx, `select count(*) from system_slot_product s join product p on p.id = s.product_id where p.name = 'boreal-edge-55'`).Scan(&pins); err != nil || pins == 0 {
		t.Errorf("mr55's main display pins boreal-edge-55 %d times (%v) after the upgrade, want its pin kept", pins, err)
	}

	// A re-run of the backfill finds nothing to do.
	before := snapshot(t, conn)
	if _, err := conn.Exec(ctx, labCatalogLocalUpSQL(t)); err != nil {
		t.Fatalf("re-apply the lab catalog backfill: %v", err)
	}
	if again := snapshot(t, conn); !slices.Equal(before, again) {
		t.Error("a second run of the backfill changed the catalog")
	}

	// A lab on the upgraded install seeds its catalog over the rows it kept,
	// creating the rest, and leaves the kept ones' uuids where they were.
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed after the upgrade: %v", err)
	}
	for catalog, names := range kept {
		for _, n := range names {
			if got := idOf(t, conn, catalog, "local", n); got != ids[catalog+"/"+n] {
				t.Errorf("%s %s is %q after the lab seed, want the kept row %s", catalog, n, got, ids[catalog+"/"+n])
			}
		}
	}
	for _, r := range labRows(t, conn) {
		if r.Namespace != storage.NamespaceLocal {
			t.Errorf("%s %s is %s/ after the lab seed, want local/", r.Catalog, r.Name, r.Namespace)
		}
	}
}
