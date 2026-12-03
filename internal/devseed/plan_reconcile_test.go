package devseed_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// tableCounts is every public table's row count, by table, the snapshot two
// seeds of one plan are compared by.
func tableCounts(t *testing.T, ctx context.Context, conn *pgx.Conn) map[string]int64 {
	t.Helper()
	rows, err := conn.Query(ctx, `select tablename from pg_tables where schemaname = 'public' order by 1`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	out := map[string]int64{}
	for _, tb := range tables {
		var n int64
		if err := conn.QueryRow(ctx, fmt.Sprintf(`select count(*) from %q`, tb)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		out[tb] = n
	}
	return out
}

func countDiff(a, b map[string]int64) []string {
	var out []string
	for k, v := range b {
		if a[k] != v {
			out = append(out, fmt.Sprintf("%s %d -> %d", k, a[k], v))
		}
	}
	sort.Strings(out)
	return out
}

// The learner's lab re-runs cleanly (#2932, ADR-2863): a plan seeded twice,
// its scene included, changes nothing the second time, not one row of any
// table, so a kept lab's re-run reconciles what exists instead of failing on
// it or doubling it.
func TestSeedPlanTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	var outposts []string
	for _, s := range p.Sites {
		outposts = append(outposts, scenario.SiteOutpost(s.Name))
	}
	planOutposts(t, ctx, gw, outposts...)
	opts := devseed.PlanOptions{Endpoints: true, OutpostFor: scenario.SiteOutpost, Scene: "training"}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	before := tableCounts(t, ctx, conn)
	var mark string
	if err := conn.QueryRow(ctx, `select coalesce((select id::text from audit_log order by id desc limit 1), '')`).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatalf("a second seed of the same plan failed: %v", err)
	}
	if d := countDiff(before, tableCounts(t, ctx, conn)); len(d) > 0 {
		t.Fatalf("a second seed of the same plan changed rows:\n%s\naudited: %s", strings.Join(d, "\n"), auditedSince(t, ctx, conn, mark))
	}
}

// A seed cut short re-runs to the whole plan (#2932): the rows the first run
// wrote are found, not created again, and the rest are created.
func TestSeedPlanFinishesWhatAnEarlierSeedLeft(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	var outposts []string
	for _, s := range p.Sites {
		outposts = append(outposts, scenario.SiteOutpost(s.Name))
	}
	planOutposts(t, ctx, gw, outposts...)
	small := corporatePlan(t, 20)
	small.Sites = small.Sites[:1]
	small.Sites[0].Systems = small.Sites[0].Systems[:3]
	small.Sites[0].Pushers = nil
	opts := devseed.PlanOptions{Endpoints: true, OutpostFor: scenario.SiteOutpost, Scene: "training"}
	if _, err := devseed.SeedPlan(ctx, gw, "", small, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatalf("the whole plan over a partial one: %v", err)
	}
	var systems int
	if err := conn.QueryRow(ctx, `select count(*) from system s where s.name like 'hq-%' or s.name like 'regional-%' or s.name like 'branch-%'`).Scan(&systems); err != nil {
		t.Fatal(err)
	}
	if systems != p.Totals.Systems {
		t.Fatalf("the plan's systems after finishing a partial seed: %d, want %d", systems, p.Totals.Systems)
	}
}

// auditedSince is what the audit log recorded after mark, by verb and
// resource, to say which write a re-seed should not have made.
func auditedSince(t *testing.T, ctx context.Context, conn *pgx.Conn, mark string) string {
	t.Helper()
	rows, err := conn.Query(ctx, `select verb || ' ' || resource || ' x' || count(*) from audit_log where $1 = '' or id > $1::uuid group by verb, resource order by 1`, mark)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// A seed cut off between a component's endpoints finishes on a re-run
// (#2932): the conference video bar is planned with two (its https API and
// its control socket), and a re-seed of a lab holding only the first creates
// the second, keeping the first as it was.
func TestSeedPlanFinishesAComponentsEndpoints(t *testing.T) {
	t.Parallel()
	ctx, gw, _ := openSeededGateway(t)
	p := corporatePlan(t, 20)
	var outposts []string
	for _, s := range p.Sites {
		outposts = append(outposts, scenario.SiteOutpost(s.Name))
	}
	planOutposts(t, ctx, gw, outposts...)
	opts := devseed.PlanOptions{Endpoints: true, OutpostFor: scenario.SiteOutpost}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	bar, err := gw.GetComponent(ctx, "hq-divisible-conference-1-video-bar-1", all)
	if err != nil {
		t.Fatal(err)
	}
	eps, err := gw.ListComponentEndpoints(ctx, bar.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("the conference video bar holds %d endpoints, want its two planned ones", len(eps))
	}
	kept, gone := eps[0], eps[1]
	if err := gw.DeleteEndpoint(ctx, "", gone.ID, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	after, err := gw.ListComponentEndpoints(ctx, bar.ID)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, e := range after {
		names[e.Name] = e.ID
	}
	if len(after) != 2 || names[kept.Name] != kept.ID || names[gone.Name] == "" {
		t.Fatalf("after the re-seed the bar holds %+v, want %s kept and %s created again", after, kept.Name, gone.Name)
	}
}
