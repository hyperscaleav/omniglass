package storage_test

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labload"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// structure is a snapshot with its rates dropped and its lists in one order:
// what the catalog says, not how fast its keys move. A component rule names
// only the products that fill the standards compared. A standard rule renamed
// <standard>-<rule> for a name clash reads by the template's name.
func structure(snap capacity.CatalogSnapshot, standards []string) capacity.CatalogSnapshot {
	var out capacity.CatalogSnapshot
	used := map[string]bool{}
	for _, s := range snap.Standards {
		if !slices.Contains(standards, s.Name) {
			continue
		}
		ns := capacity.SnapshotStandard{Name: s.Name, Slots: slices.Clone(s.Slots)}
		slices.SortFunc(ns.Slots, func(a, b capacity.SnapshotSlot) int {
			return strings.Compare(a.Name+"/"+a.Product, b.Name+"/"+b.Product)
		})
		for _, sl := range ns.Slots {
			used[sl.Product] = true
		}
		for _, r := range s.Rules {
			r.Name = strings.TrimPrefix(r.Name, s.Name+"-")
			r.Fault = capacity.CatalogFault{}
			r.Reads = slices.Clone(r.Reads)
			slices.SortFunc(r.Reads, func(a, b capacity.CatalogRead) int { return strings.Compare(a.Slot+"/"+a.Key, b.Slot+"/"+b.Key) })
			ns.Rules = append(ns.Rules, r)
		}
		slices.SortFunc(ns.Rules, func(a, b capacity.SnapshotSystemRule) int { return strings.Compare(a.Name, b.Name) })
		out.Standards = append(out.Standards, ns)
	}
	slices.SortFunc(out.Standards, func(a, b capacity.SnapshotStandard) int { return strings.Compare(a.Name, b.Name) })
	used[storage.ServerProductName], used[storage.OutpostProductName] = true, true
	for _, p := range snap.Products {
		if !used[p.Name] {
			continue
		}
		np := capacity.SnapshotProduct{Name: p.Name}
		for _, k := range p.Keys {
			np.Keys = append(np.Keys, capacity.SnapshotKey{Key: k.Key, Lane: k.Lane})
		}
		out.Products = append(out.Products, np)
	}
	slices.SortFunc(out.Products, func(a, b capacity.SnapshotProduct) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range snap.ComponentRules {
		var ps []string
		for _, p := range r.Products {
			if used[p] {
				ps = append(ps, p)
			}
		}
		slices.Sort(ps)
		r.Products, r.Transports = ps, slices.Sorted(slices.Values(r.Transports))
		out.ComponentRules = append(out.ComponentRules, r)
	}
	slices.SortFunc(out.ComponentRules, func(a, b capacity.SnapshotComponentRule) int {
		return strings.Compare(a.Name+"/"+strings.Join(a.Products, ","), b.Name+"/"+strings.Join(b.Products, ","))
	})
	out.CalcRules = slices.Clone(snap.CalcRules)
	slices.SortFunc(out.CalcRules, func(a, b capacity.SnapshotCalcRule) int { return strings.Compare(a.Name, b.Name) })
	out.PlatformRules = slices.Clone(snap.PlatformRules)
	slices.SortFunc(out.PlatformRules, func(a, b capacity.SnapshotPlatformRule) int { return strings.Compare(a.Name, b.Name) })
	for _, e := range snap.Endpoints {
		out.Endpoints = append(out.Endpoints, capacity.SnapshotEndpoint{Key: e.Key, Lane: e.Lane})
	}
	return out
}

// diffStructure names each part of two structures that differs.
func diffStructure(got, want capacity.CatalogSnapshot) []string {
	var out []string
	part := func(name string, g, w any) {
		if !reflect.DeepEqual(g, w) {
			out = append(out, fmt.Sprintf("%s:\n  database %+v\n  lab      %+v", name, g, w))
		}
	}
	part("standards", len(got.Standards), len(want.Standards))
	for i := range min(len(got.Standards), len(want.Standards)) {
		g, w := got.Standards[i], want.Standards[i]
		part(w.Name+" slots", g.Slots, w.Slots)
		part(w.Name+" rules", g.Rules, w.Rules)
	}
	part("products", got.Products, want.Products)
	part("component rules", got.ComponentRules, want.ComponentRules)
	part("calc rules", got.CalcRules, want.CalcRules)
	part("platform rules", got.PlatformRules, want.PlatformRules)
	return out
}

// The catalog read from a database the lab seeded has the structure the
// lab's own snapshot reads from its files (#3619): the same standards with
// the same slots, counts and quorums, the same rules reading the same keys,
// the same products reporting the same keys, each component rule bound to
// the same products and transports. Only how the bench drove its
// fleet is left out of the lab's side: the rules it could not fire and the
// keys it never landed are the bench's, not the catalog's. Rates are not
// compared: the database holds none.
func TestTheCatalogReadFromTheDatabaseIsTheLabs(t *testing.T) {
	t.Parallel()
	m, err := scenario.Shipped(labload.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	// The smallest plan that holds a system of every standard, as the lab's
	// snapshot reads each standard from its first planned system.
	var plan *scenario.Plan
	for _, size := range []int{50, 250, 1000} {
		if size < scenario.MinSystems(m) {
			continue
		}
		p, err := scenario.Resolve(m, cat, size)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range p.Totals.Standards {
			if s.Count > 0 {
				n++
			}
		}
		if n == len(m.Standards) {
			plan = p
			break
		}
	}
	if plan == nil {
		t.Fatal("no plan holds every standard")
	}

	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	got, err := gw.CatalogStructure(ctx)
	if err != nil {
		t.Fatal(err)
	}

	drive := labload.BenchDrive
	drive.Undriven, drive.Unlanded = nil, nil
	lab, err := labload.CatalogSnapshot(labload.Scenario, drive)
	if err != nil {
		t.Fatal(err)
	}
	var standards []string
	for _, s := range lab.Standards {
		standards = append(standards, s.Name)
	}
	if len(standards) == 0 {
		t.Fatal("the lab snapshot holds no standard")
	}
	gs, ls := structure(got, standards), structure(lab, standards)
	for _, d := range diffStructure(gs, ls) {
		t.Error(d)
	}
	rulesOf := func(s capacity.CatalogSnapshot) (n int) {
		for _, st := range s.Standards {
			n += len(st.Rules)
		}
		return n
	}
	if len(ls.Standards) < 5 || rulesOf(ls) == 0 || len(ls.ComponentRules) == 0 || len(ls.CalcRules) == 0 || len(ls.PlatformRules) == 0 {
		t.Fatalf("the lab's structure is too small to compare: %+v", ls)
	}
	t.Logf("compared %d standards, %d standard rules, %d products, %d component rules, %d calc rules, %d platform rules",
		len(gs.Standards), rulesOf(gs), len(gs.Products), len(gs.ComponentRules), len(gs.CalcRules), len(gs.PlatformRules))

	// Every rate the database read is zero, and the endpoint checks it reads
	// land the keys the lab's endpoint check does, on a share of the members.
	for _, p := range got.Products {
		for _, k := range p.Keys {
			if k.SamplesPerS != 0 || k.ChangesPerS != 0 || k.Fault != (capacity.CatalogFault{}) {
				t.Errorf("%s %s carries a rate: %+v", p.Name, k.Key, k)
			}
		}
	}
	for _, e := range lab.Endpoints {
		i := slices.IndexFunc(got.Endpoints, func(g capacity.SnapshotEndpoint) bool { return g.Key == e.Key })
		if i < 0 || got.Endpoints[i].Share <= 0 || got.Endpoints[i].Share > 1 || got.Endpoints[i].Lane != e.Lane {
			t.Errorf("endpoint %s: read %+v", e.Key, got.Endpoints)
		}
	}
	// No server has started on this database and the plan places no outpost.
	want := []capacity.SnapshotSlot{{Product: storage.ServerProductName}, {Product: storage.OutpostProductName}}
	if !reflect.DeepEqual(got.Platform.Slots, want) {
		t.Errorf("platform %+v, want %+v", got.Platform.Slots, want)
	}
	t.Logf("endpoints %+v", got.Endpoints)

	// A binding switched off for one product drops that product from the
	// rule, and only that one.
	productsOf := func(s capacity.CatalogSnapshot, rule string) (out []string) {
		for _, r := range s.ComponentRules {
			if r.Name == rule {
				out = append(out, r.Products...)
			}
		}
		return out
	}
	var rule string
	for _, r := range got.ComponentRules {
		if len(r.Products) >= 2 {
			rule = r.Name
			break
		}
	}
	if rule == "" {
		t.Fatal("no component rule is bound to two products")
	}
	before := productsOf(got, rule)
	off, all := false, scope.Set{All: true}
	if _, err := gw.UpdateEventRuleBinding(ctx, "", rule, "product:"+before[0],
		storage.EventRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true, Value: &off}}, all, all); err != nil {
		t.Fatal(err)
	}
	after, err := gw.CatalogStructure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := productsOf(after, rule); !reflect.DeepEqual(got, before[1:]) {
		t.Errorf("%s switched off for %s is bound to %v, want %v", rule, before[0], got, before[1:])
	}
}
