package seed_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// TestSeedShipsARuleDisabled boots the seed and reads each official event
// rule's state back (#1985): a rule the seed marks disabled lands off, the
// rest on, and db-size-growing, which a fleet onboarded in a database's first
// week alarms as bloat would, is one of the off ones. A second boot keeps it.
func TestSeedShipsARuleDisabled(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	raw, err := seed.FactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var facts struct {
		EventRules []struct {
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		} `json:"event_rules"`
	}
	if err := json.Unmarshal(raw, &facts); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	for boot := 1; boot <= 2; boot++ {
		if err := seed.Run(ctx, gw); err != nil {
			t.Fatalf("boot %d: %v", boot, err)
		}
		off := map[string]bool{}
		for _, f := range facts.EventRules {
			r, err := gw.GetEventRule(ctx, f.Name, all)
			if err != nil {
				t.Fatalf("boot %d: %s: %v", boot, f.Name, err)
			}
			if r.Enabled == f.Disabled {
				t.Errorf("boot %d: %s enabled %v, want %v", boot, f.Name, r.Enabled, !f.Disabled)
			}
			off[f.Name] = !r.Enabled
		}
		if !off["db-size-growing"] {
			t.Errorf("boot %d: db-size-growing ships enabled, want it off", boot)
		}
	}
}

// TestSeedBindsEveryOfficialRule boots the seed and reads where each official
// rule applies (#3252, #3254): every one is bound somewhere, by the products
// reporting its key (a platform rule by the platform products, a device rule
// by the lab's products once its catalog is seeded), and
// reachability-lost by every transport whose probe lands its key; the bindings are the seed's own
// (official), and a second boot adds none and keeps an override on one.
func TestSeedBindsEveryOfficialRule(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	// A rule on a device key no shipped product reports (lamp-out on a
	// projector's lamp) is bound nowhere by the boot seed alone: no product
	// it fits ships (ADR-3250). Every other is bound.
	unbound, err := gw.UnboundOfficialEventRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range unbound {
		fits, err := gw.RuleBindOptions(ctx, "component-event", name, "product", all)
		if err != nil {
			t.Fatal(err)
		}
		if len(fits) != 0 {
			t.Errorf("official rule %s is bound nowhere, yet fits shipped products %v", name, fits)
		}
	}
	points := func(rule string) map[string]bool {
		t.Helper()
		bs, err := gw.ListEventRuleBindings(ctx, rule, all)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, b := range bs {
			if !b.Official {
				t.Errorf("%s's shipped binding to %s %s%s is not official", rule, b.Point, b.Product, b.Transport)
			}
			out[b.Point+":"+b.Product+b.Transport] = true
		}
		return out
	}
	// reachability-lost binds to every transport whose probe lands its key,
	// read from the registry, udp included (it is not dialed, yet its probe
	// reports endpoint-reachable).
	reach := points("reachability-lost")
	var want []string
	for _, tr := range transport.All() {
		if slices.Contains(tr.ProbeKeys, "endpoint-reachable") {
			want = append(want, "transport:"+tr.Name)
		}
	}
	if len(want) == 0 || !slices.Contains(want, "transport:udp") {
		t.Fatalf("the registry names no udp probe of endpoint-reachable: %v", want)
	}
	for _, w := range want {
		if !reach[w] {
			t.Errorf("reachability-lost is not bound to %s: %v", w, reach)
		}
	}
	if len(reach) != len(want) {
		t.Errorf("reachability-lost binds %v, want exactly the transports probing its key %v", reach, want)
	}
	if p := points("outpost-silent"); !p["product:"+storage.OutpostProductName] {
		t.Errorf("outpost-silent is not bound to the outpost product: %v", p)
	}
	if p := points("rule-sweep-stalled"); !p["product:"+storage.ServerProductName] {
		t.Errorf("rule-sweep-stalled is not bound to the server product: %v", p)
	}
	// The lab's catalog binds the rest to its own products that report them.
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatal(err)
	}
	if unbound, err := gw.UnboundOfficialEventRules(ctx); err != nil || len(unbound) != 0 {
		t.Errorf("with the lab catalog, official rules bound nowhere: %v (%v)", unbound, err)
	}
	if p := points("port-link-down"); len(p) == 0 {
		t.Error("port-link-down is bound to no product whose driver emits link-state")
	}
	if p := points(storage.OutletRule); len(p) == 0 {
		t.Error("the outlet rule is bound to no product whose driver reads outlet-state")
	}
	off := false
	if _, err := gw.UpdateEventRuleBinding(ctx, "", "reachability-lost", "transport:tcp",
		storage.EventRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true, Value: &off}}, all, all); err != nil {
		t.Fatal(err)
	}
	before := len(reach)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if n := len(points("reachability-lost")); n != before {
		t.Errorf("a second boot moved reachability-lost's bindings from %d to %d", before, n)
	}
	b, err := gw.GetEventRuleBinding(ctx, "reachability-lost", "transport:tcp", all)
	if err != nil || b.Overrides.Enabled == nil || *b.Overrides.Enabled {
		t.Errorf("a second boot touched the override on a shipped binding: %+v (%v)", b, err)
	}
}

// TestPlatformRulesFitThePlatformProductsOnly reads where the seed binds each
// shipped rule on a platform key, and where such a key fits (#3258): the
// platform keys a product reports are data (writerclass), read by the one
// fit every binding takes, so a rule on a key the server lands on itself is
// bound to the server product, one on a key landed on an outpost's
// component to the outpost product, and to no other product; an operator's
// rule on such a key binds to that platform product and is refused,
// naming the key, on any other.
func TestPlatformRulesFitThePlatformProductsOnly(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	server, outpost := writerclass.ServerComponentKeys(), writerclass.OutpostComponentKeys()
	rs, err := gw.ListEventRules(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, r := range rs {
		onServer, onOutpost := slices.Contains(server, r.SampleKey), slices.Contains(outpost, r.SampleKey)
		if !r.Official || (!onServer && !onOutpost) {
			continue
		}
		checked++
		bs, err := gw.ListEventRuleBindings(ctx, r.Name, all)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, b := range bs {
			got = append(got, b.Point+":"+b.Product+b.Transport)
		}
		var want []string
		if onOutpost {
			want = append(want, "product:"+storage.OutpostProductName)
		}
		if onServer {
			want = append(want, "product:"+storage.ServerProductName)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s on %s binds %v, want exactly %v", r.Name, r.SampleKey, got, want)
		}
	}
	if checked == 0 {
		t.Fatal("no shipped rule reads a platform key")
	}

	// An operator's rule on a key only the server lands on itself fits the
	// server product, and no other.
	var key string
	for _, k := range server {
		if !slices.Contains(outpost, k) {
			key = k
			break
		}
	}
	if key == "" {
		t.Fatal("no platform key lands on the server alone")
	}
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "platform-fit", SampleKey: key,
		Fire: rules.Criteria{Expr: "true"}, FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateEventRuleBinding(ctx, "", "platform-fit", storage.EventRuleBindingSpec{Product: storage.ServerProductName}, all, all); err != nil {
		t.Errorf("binding a rule on %s to the server product: %v", key, err)
	}
	for _, p := range []string{storage.OutpostProductName, storagetest.MintProduct(t, ctx, gw, "display").Name} {
		_, err := gw.CreateEventRuleBinding(ctx, "", "platform-fit", storage.EventRuleBindingSpec{Product: p}, all, all)
		if !errors.Is(err, storage.ErrEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"`+key+`"`) {
			t.Errorf("binding a rule on %s to %s: %v, want ErrEventRuleBindingUnfit naming the key", key, p, err)
		}
	}
}
