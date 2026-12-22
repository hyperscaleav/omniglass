package labcatalog_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// bootSeeded is a fresh database after a server's first boot: migrated and
// boot-seeded, nothing of a lab's.
func bootSeeded(t *testing.T) (storage.Gateway, *pgx.Conn) {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("boot seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return gw, conn
}

// labRow is one row of the lab's names in a catalog table, as stored.
type labRow struct {
	Catalog, Namespace, Name, ID string
	Official                     bool
}

// labRows reads every vendor, product and driver row holding one of the lab
// catalog's names, in any namespace.
func labRows(t *testing.T, conn *pgx.Conn) []labRow {
	t.Helper()
	var out []labRow
	for catalog, names := range labNames() {
		rows, err := conn.Query(context.Background(),
			`select namespace, name, id::text, official from `+catalog+` where name = any($1) order by name, namespace`, names)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (labRow, error) {
			l := labRow{Catalog: catalog}
			return l, r.Scan(&l.Namespace, &l.Name, &l.ID, &l.Official)
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	return out
}

// labNames is the lab catalog's names, by the table that holds them.
func labNames() map[string][]string {
	out := map[string][]string{}
	for _, v := range labcatalog.Vendors() {
		out["vendor"] = append(out["vendor"], v.Name)
	}
	for _, p := range labcatalog.Products() {
		out["product"] = append(out["product"], p.Name)
	}
	for _, d := range labcatalog.Drivers() {
		out["driver"] = append(out["driver"], d.Name)
	}
	for _, pt := range labcatalog.PropertyTypes() {
		out["property_type"] = append(out["property_type"], pt.Name)
	}
	return out
}

// A server that is not a lab boots with the generic catalog only: no vendor,
// product or driver of the lab's fictional brand universe (ADR-3250).
func TestAFreshServerHoldsNoLabBrand(t *testing.T) {
	t.Parallel()
	_, conn := bootSeeded(t)
	if got := labRows(t, conn); len(got) > 0 {
		t.Fatalf("a fresh, boot-seeded server holds %d of the lab's rows, first %+v; the boot seed ships none of them", len(got), got[0])
	}
	// The generic floor is still there.
	for _, name := range []string{"generic-device", "generic-app", "generic-service", "omniglass-server"} {
		var n int
		if err := conn.QueryRow(context.Background(), `select count(*) from product where namespace = 'builtin' and name = $1`, name).Scan(&n); err != nil || n != 1 {
			t.Errorf("builtin product %s: %d rows (%v), want 1", name, n, err)
		}
	}
}

// A lab writes its catalog as its own rows: every vendor, product and driver
// local, none official, each product naming the lab's vendor and driver.
func TestTheLabSeedsItsCatalogAsLocalRows(t *testing.T) {
	t.Parallel()
	gw, conn := bootSeeded(t)
	ctx := context.Background()
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}
	got := labRows(t, conn)
	want := 0
	for _, names := range labNames() {
		want += len(names)
	}
	if len(got) != want {
		t.Fatalf("the lab seed left %d rows of its names, want %d (one each)", len(got), want)
	}
	for _, r := range got {
		if r.Namespace != storage.NamespaceLocal || r.Official {
			t.Errorf("%s %s is %s/ (official %v), want local/ and not official", r.Catalog, r.Name, r.Namespace, r.Official)
		}
	}
	for _, p := range labcatalog.Products() {
		got, err := gw.GetProduct(ctx, p.Name)
		if err != nil {
			t.Fatalf("product %s: %v", p.Name, err)
		}
		if deref(got.VendorName) != p.Vendor || deref(got.DriverName) != p.Driver || got.ComponentType != p.ComponentType || got.Kind != p.Kind {
			t.Errorf("product %s reads vendor %q driver %q type %q kind %q, want %q %q %q %q", p.Name,
				deref(got.VendorName), deref(got.DriverName), got.ComponentType, got.Kind, p.Vendor, p.Driver, p.ComponentType, p.Kind)
		}
		contract, err := gw.ListProductProperties(ctx, p.Name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range p.Properties {
			if !slices.ContainsFunc(contract, func(pp storage.ProductProperty) bool { return pp.PropertyTypeName == line.Name }) {
				t.Errorf("product %s declares no %s, want the lab's contract line", p.Name, line.Name)
			}
		}
	}
}

// snapshot is everything the lab seed writes, as stored: each lab row with
// its update stamp, each contract line of a lab product, and the audit count.
func snapshot(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	ctx := context.Background()
	var out []string
	names := labNames()
	for _, catalog := range []string{"vendor", "driver", "product"} {
		rows, err := conn.Query(ctx, `select to_jsonb(t)::text from `+catalog+` t where name = any($1) order by id`, names[catalog])
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	rows, err := conn.Query(ctx, `select to_jsonb(pp)::text from product_property pp join product p on p.id = pp.product_id
		where p.name = any($1) order by pp.product_id, pp.property_type_id`, labNames()["product"])
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	var audits int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	return append(append(out, lines...), fmt.Sprintf("audit rows: %d", audits))
}

// A second lab seed is a no-op: every row already reads as the lab declares,
// so nothing is written and nothing audited.
func TestALabReseedChangesNothing(t *testing.T) {
	t.Parallel()
	gw, conn := bootSeeded(t)
	ctx := context.Background()
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}
	before := snapshot(t, conn)
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab re-seed: %v", err)
	}
	after := snapshot(t, conn)
	if !slices.Equal(before, after) {
		for i := range min(len(before), len(after)) {
			if before[i] != after[i] {
				t.Fatalf("the re-seed changed a row:\nbefore %s\nafter  %s", before[i], after[i])
			}
		}
		t.Fatalf("the re-seed changed the row count: %d then %d", len(before), len(after))
	}
}

// A kept lab whose catalog drifted from this release's (an older release's
// driver, an operator's edit) is brought back on its next seed, through the
// audited update path.
func TestTheLabSeedBringsADriftedRowBack(t *testing.T) {
	t.Parallel()
	gw, _ := bootSeeded(t)
	ctx := context.Background()
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}
	d := labcatalog.Drivers()[0]
	p := labcatalog.Products()[0]
	stale, other := "an older label", "generic-app"
	if _, err := gw.UpdateDriver(ctx, "", d.Name, storage.DriverPatch{Label: &stale}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.UpdateProduct(ctx, "", p.Name, storage.ProductPatch{Label: &stale, ComponentType: &other}); err != nil {
		t.Fatal(err)
	}
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab re-seed: %v", err)
	}
	gotD, err := gw.GetDriver(ctx, d.Name)
	if err != nil {
		t.Fatal(err)
	}
	if gotD.Label != d.Label {
		t.Errorf("driver %s label %q after the re-seed, want %q", d.Name, gotD.Label, d.Label)
	}
	gotP, err := gw.GetProduct(ctx, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if gotP.Label != p.Label || gotP.ComponentType != p.ComponentType {
		t.Errorf("product %s reads %q, %s after the re-seed, want %q, %s", p.Name, gotP.Label, gotP.ComponentType, p.Label, p.ComponentType)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// The lab binds the official rules only to its own products: an operator's
// product reporting an official rule's key is bound by the operator, by hand,
// never officially by the lab's seed (#3329). battery-low reads
// battery-charge; an operator's UPS declaring it is left unbound, while the
// lab's own products reporting it are bound.
func TestTheLabBindsOfficialRulesOnlyToItsOwnProducts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, conn := bootSeeded(t)
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "my-ups", Label: "My UPS"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into product_metric (product_id, metric_type_id)
		select p.id, m.id from product p, metric_type m where p.name = 'my-ups' and m.name = 'battery-charge'`); err != nil {
		t.Fatal(err)
	}
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatal(err)
	}
	bound := func(where string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from component_event_rule_binding b join product p on p.id = b.product_id
			join component_event_rule r on r.id = b.rule_id where r.name = 'battery-low' and `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := bound(`p.name = 'my-ups'`); n != 0 {
		t.Errorf("the operator's product carries %d bindings of battery-low after the lab's seed, want none", n)
	}
	if n := bound(`p.namespace = 'local' and b.official`); n == 0 {
		t.Error("no lab product carries an official binding of battery-low")
	}
}
