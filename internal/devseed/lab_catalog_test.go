package devseed_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
)

// Both shipped labs seed their whole fleet over a boot seed that ships no
// fictional brand (ADR-3250): the lab writes its vendors, products and
// drivers as local rows first, every component lands on its planned product,
// and a second seed leaves the catalog as the first left it.
func TestSeedPlanSeedsTheLabCatalogAsLocalRows(t *testing.T) {
	t.Parallel()
	for name, plan := range map[string]func(testing.TB, int) *scenario.Plan{
		"corporate": corporatePlan, "university": universityPlan,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, gw, conn := openSeededGateway(t)
			p := plan(t, 20)
			res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{})
			if err != nil {
				t.Fatal(err)
			}
			want := p.Totals.Components
			for _, site := range p.Sites {
				for _, ps := range site.Pushers {
					if ps.IsComponent() {
						want++
					}
				}
			}
			if res.Components != want {
				t.Fatalf("seeded %d components, want the plan's %d", res.Components, want)
			}

			// Every component of a lab product is of the lab's local row.
			lab := map[string]bool{}
			for _, lp := range labcatalog.Products() {
				lab[lp.Name] = true
			}
			rows, err := conn.Query(ctx, `select p.name, p.namespace, count(*) from component c join product p on p.id = c.product_id group by 1, 2`)
			if err != nil {
				t.Fatal(err)
			}
			type use struct {
				product, namespace string
				n                  int
			}
			uses, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (use, error) {
				var u use
				return u, r.Scan(&u.product, &u.namespace, &u.n)
			})
			if err != nil {
				t.Fatal(err)
			}
			onLab := 0
			for _, u := range uses {
				if !lab[u.product] {
					continue
				}
				onLab += u.n
				if u.namespace != "local" {
					t.Errorf("%d components are of %s/%s, want the lab's local row", u.n, u.namespace, u.product)
				}
			}
			if onLab == 0 {
				t.Fatal("no component is of a lab product; the check checked nothing")
			}
			var builtin int
			if err := conn.QueryRow(ctx, `select (select count(*) from vendor where namespace = 'builtin' and name = any($1))
				+ (select count(*) from product where namespace = 'builtin' and name = any($2))`,
				labVendorNames(), keys(lab)).Scan(&builtin); err != nil {
				t.Fatal(err)
			}
			if builtin != 0 {
				t.Errorf("%d builtin rows hold a lab name after the lab seed", builtin)
			}

			// The re-seed leaves the catalog rows as they were.
			before := catalogRows(t, conn)
			if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
				t.Fatalf("re-seed: %v", err)
			}
			if after := catalogRows(t, conn); after != before {
				t.Errorf("the re-seed changed the catalog rows")
			}
		})
	}
}

func labVendorNames() []string {
	var out []string
	for _, v := range labcatalog.Vendors() {
		out = append(out, v.Name)
	}
	return out
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// catalogRows is every vendor, driver and product row as stored, update
// stamps included, as one string.
func catalogRows(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var out string
	if err := conn.QueryRow(t.Context(), `select
		(select coalesce(string_agg(to_jsonb(v)::text, ',' order by v.id), '') from vendor v) ||
		(select coalesce(string_agg(to_jsonb(d)::text, ',' order by d.id), '') from driver d) ||
		(select coalesce(string_agg(to_jsonb(p)::text, ',' order by p.id), '') from product p)`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
