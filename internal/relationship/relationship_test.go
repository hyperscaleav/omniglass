package relationship_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// The shipped catalog parses, and phase 0 builds observation exactly as the
// design's row says (#3624): observes / observed by, a component observing a
// component or a system on a record or a card slot, key and value as its own
// columns, update on the upstream, one subject per record.
func TestTheShippedCatalogHoldsObservation(t *testing.T) {
	t.Parallel()
	got := relationship.Names()
	if strings.Join(got, ",") != "observation" {
		t.Fatalf("catalog types = %v, want [observation] in phase 0", got)
	}
	o, ok := relationship.ByName(relationship.TypeObservation)
	if !ok {
		t.Fatal("no observation type")
	}
	if o.UpstreamVerb != "observes" || o.DownstreamVerb != "observed by" {
		t.Errorf("verbs = %q / %q", o.UpstreamVerb, o.DownstreamVerb)
	}
	if !o.AllowsEnd("upstream", "component") || o.AllowsEnd("upstream", "system") {
		t.Errorf("upstream kinds = %v, want component only", o.UpstreamKinds)
	}
	if !o.AllowsEnd("downstream", "component") || !o.AllowsEnd("downstream", "system") {
		t.Errorf("downstream kinds = %v, want component and system", o.DownstreamKinds)
	}
	if !o.HasUpstreamInstance("records") || !o.HasUpstreamInstance("card-slots") || len(o.DownstreamInstances) != 0 {
		t.Errorf("instances = %v / %v", o.UpstreamInstances, o.DownstreamInstances)
	}
	if o.PerUpstreamInstance == nil || *o.PerUpstreamInstance != 1 || o.PerDownstream != nil {
		t.Errorf("limits = %v / %v, want one subject per record and no limit per downstream", o.PerUpstreamInstance, o.PerDownstream)
	}
	if strings.Join(o.ExtraColumns, ",") != "key,value" || o.UpstreamPermission != "update" {
		t.Errorf("extra columns %v, upstream permission %q", o.ExtraColumns, o.UpstreamPermission)
	}
	if o.OnDelete.Upstream != relationship.OnDeleteRefusedWhileFilling || o.OnDelete.Downstream != relationship.OnDeleteRemoved {
		t.Errorf("on delete = %+v", o.OnDelete)
	}
	// Slot filling arrives in phase 4 of #3624: until then observation fills
	// no slot and explains only the values it routes.
	if o.QuorumAllowed || o.FillsSlots || !o.Proposals || o.Freshness != "observer_record" {
		t.Errorf("quorum %v fills %v proposals %v freshness %q", o.QuorumAllowed, o.FillsSlots, o.Proposals, o.Freshness)
	}
	if !o.Has(relationship.BehaviorExplains) || !o.Has(relationship.BehaviorRoutesValues) || len(o.Behaviors) != 2 {
		t.Errorf("behaviors = %+v", o.Behaviors)
	}
	for _, b := range o.Behaviors {
		if b.Name == relationship.BehaviorExplains && strings.Join(b.Scopes, ",") != "routed_values" {
			t.Errorf("explains scopes = %v, want routed_values alone", b.Scopes)
		}
	}
	if o.Table() != "observation_relationship" {
		t.Errorf("table = %q", o.Table())
	}
}

// A row the code cannot honor is refused at parse, naming the fault.
func TestACatalogRowTheCodeCannotHonorIsRefused(t *testing.T) {
	t.Parallel()
	base := `relationship_types:
  - name: observation
    upstream_verb: observes
    downstream_verb: observed by
    upstream_kinds: [component]
    downstream_kinds: [system]
    upstream_permission: update
    on_delete: { upstream: removed, downstream: removed }
    freshness: next_poll
`
	if _, err := relationship.Parse([]byte(base)); err != nil {
		t.Fatalf("a well-formed row: %v", err)
	}
	for name, c := range map[string]struct{ from, to, want string }{
		"an unknown behavior":      {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: teleports }]\n", "unknown behavior"},
		"explains with no scope":   {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: explains }]\n", "explains takes scopes"},
		"an unheld extra column":   {"freshness: next_poll\n", "freshness: next_poll\n    extra_columns: [colour]\n", "no table can hold"},
		"a location end":           {"downstream_kinds: [system]", "downstream_kinds: [location]", "want component or system"},
		"an unknown permission":    {"upstream_permission: update", "upstream_permission: admin", "want read or update"},
		"an unknown on-delete":     {"upstream: removed", "upstream: shrugs", "want removed"},
		"an unknown freshness":     {"freshness: next_poll", "freshness: eventually", "freshness"},
		"an unknown field":         {"freshness: next_poll\n", "freshness: next_poll\n    colour: blue\n", "colour"},
		"a limit below one":        {"freshness: next_poll\n", "freshness: next_poll\n    per_downstream: 0\n", "below one"},
		"a type name of two words": {"name: observation", "name: observed-by", "one lower-case word"},
	} {
		_, err := relationship.Parse([]byte(strings.Replace(base, c.from, c.to, 1)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
		}
	}
}

// The view the catalog implies reads each type's live rows with each end as a
// kind and an id, and every extra column a type has.
func TestTheViewReadsEachTypesLiveRows(t *testing.T) {
	t.Parallel()
	sql := relationship.ViewSelect(relationship.Catalog())
	for _, want := range []string{
		"'observation'::text AS relationship_type",
		"'component'::text AS upstream_kind",
		"r.upstream_component_id AS upstream_id",
		"CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind",
		"COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id",
		"r.key_id", "r.value",
		"FROM public.observation_relationship r\n  WHERE r.ended_at IS NULL",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("view select lacks %q:\n%s", want, sql)
		}
	}
}
