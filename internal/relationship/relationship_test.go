package relationship_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// The shipped catalog parses, and it builds observation exactly as the
// design's row says (#3624): observes / observed by, a component observing a
// component or a system on a record or a card slot, key and value as its own
// columns, update on the upstream, one subject per record.
func TestTheShippedCatalogHoldsObservation(t *testing.T) {
	t.Parallel()
	got := relationship.Names()
	if strings.Join(got, ",") != "connection,host,management,observation,power,signal" {
		t.Fatalf("catalog types = %v, want [connection host management observation power signal]", got)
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

// Management as the design's row says (#3633): manages / managed by, one
// component to another on a record or a port, key and value as its own
// columns, update on the upstream, one subject per record, removed with
// either end, and it passes commands and declared values on.
func TestTheShippedCatalogHoldsManagement(t *testing.T) {
	t.Parallel()
	m, ok := relationship.ByName(relationship.TypeManagement)
	if !ok {
		t.Fatal("no management type")
	}
	if m.UpstreamVerb != "manages" || m.DownstreamVerb != "managed by" {
		t.Errorf("verbs = %q / %q", m.UpstreamVerb, m.DownstreamVerb)
	}
	if strings.Join(m.UpstreamKinds, ",") != "component" || strings.Join(m.DownstreamKinds, ",") != "component" {
		t.Errorf("kinds = %v / %v, want a component at both ends", m.UpstreamKinds, m.DownstreamKinds)
	}
	if !m.HasUpstreamInstance("records") || !m.HasUpstreamInstance("ports") || len(m.DownstreamInstances) != 0 {
		t.Errorf("instances = %v / %v", m.UpstreamInstances, m.DownstreamInstances)
	}
	if m.PerUpstreamInstance == nil || *m.PerUpstreamInstance != 1 || m.PerDownstream != nil {
		t.Errorf("limits = %v / %v", m.PerUpstreamInstance, m.PerDownstream)
	}
	if strings.Join(m.ExtraColumns, ",") != "key,value" || m.UpstreamPermission != relationship.PermissionUpdate {
		t.Errorf("extra columns %v, upstream permission %q", m.ExtraColumns, m.UpstreamPermission)
	}
	if m.OnDelete.Upstream != relationship.OnDeleteRemoved || m.OnDelete.Downstream != relationship.OnDeleteRemoved {
		t.Errorf("on delete = %+v", m.OnDelete)
	}
	if m.QuorumAllowed || m.FillsSlots || !m.Proposals || m.Freshness != "at_once" {
		t.Errorf("quorum %v fills %v proposals %v freshness %q", m.QuorumAllowed, m.FillsSlots, m.Proposals, m.Freshness)
	}
	for _, b := range []string{relationship.BehaviorExplains, relationship.BehaviorRoutesCommands, relationship.BehaviorRoutesDeclaredValues} {
		if !m.Has(b) {
			t.Errorf("management lacks %s: %+v", b, m.Behaviors)
		}
	}
	if len(m.Behaviors) != 3 || m.Has(relationship.BehaviorRoutesValues) {
		t.Errorf("behaviors = %+v", m.Behaviors)
	}
}

// Power, connection, host and signal as the design's rows say (#3634): each
// one component to another, removed with either end and open to proposals.
func TestTheShippedCatalogHoldsWhatComponentsRelyOn(t *testing.T) {
	t.Parallel()
	one := 1
	for _, want := range []relationship.Type{
		{Name: "power", UpstreamVerb: "powers", DownstreamVerb: "powered by", UpstreamInstanceRequired: true,
			UpstreamInstances: []string{"outlets", "ports", "outputs"}, DownstreamInstances: []string{"supplies"}, ExtraColumns: []string{},
			UpstreamPermission: "update", QuorumAllowed: true, Freshness: "next_poll", Behaviors: []relationship.Behavior{
				{Name: "explains", Scopes: []string{"instance_state"}},
				{Name: "takes_down", Mode: "whole", Triggers: []string{"command_on_instance", "upstream_reboot", "upstream_absent"}},
				{Name: "reads_through"}, {Name: "routes_commands"}}},
		{Name: "connection", UpstreamVerb: "connects", DownstreamVerb: "connected through",
			UpstreamInstances: []string{"ports"}, DownstreamInstances: []string{}, ExtraColumns: []string{},
			UpstreamPermission: "update", QuorumAllowed: true, Freshness: "next_poll", Behaviors: []relationship.Behavior{
				{Name: "explains", Scopes: []string{"instance_state"}}, {Name: "gates"}, {Name: "reads_through"}}},
		{Name: "host", UpstreamVerb: "hosts", DownstreamVerb: "runs on",
			UpstreamInstances: []string{"card-slots"}, DownstreamInstances: []string{}, ExtraColumns: []string{},
			PerUpstreamInstance: &one, PerDownstream: &one,
			UpstreamPermission: "read", Freshness: "next_poll", Behaviors: []relationship.Behavior{
				{Name: "explains", Scopes: []string{"instance_state"}},
				{Name: "takes_down", Mode: "in_band", Triggers: []string{"upstream_reboot", "upstream_dark"}}}},
		{Name: "signal", UpstreamVerb: "sends signal to", DownstreamVerb: "gets signal from",
			UpstreamInstances: []string{"outputs"}, DownstreamInstances: []string{"inputs"}, ExtraColumns: []string{"carries"},
			UpstreamPermission: "read", QuorumAllowed: true, Freshness: "signal_key", Behaviors: []relationship.Behavior{
				{Name: "explains", Scopes: []string{"instance_state"}}}},
	} {
		want.UpstreamKinds, want.DownstreamKinds = []string{"component"}, []string{"component"}
		want.OnDelete = relationship.OnDelete{Upstream: "removed", Downstream: "removed"}
		want.Proposals = true
		if got, _ := relationship.ByName(want.Name); !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got %+v\nwant %+v", want.Name, got, want)
		}
	}
}

// Power, observation and management always name what on the upstream they are
// on. A connection through a gateway, a program on a server and a signal whose
// output nobody wrote down name nothing.
func TestWhichTypesMustNameWhatOnTheUpstreamTheyAreOn(t *testing.T) {
	t.Parallel()
	var must []string
	for _, ty := range relationship.Catalog() {
		if ty.UpstreamInstanceRequired {
			must = append(must, ty.Name)
		}
	}
	if strings.Join(must, ",") != "management,observation,power" {
		t.Errorf("types that must name an upstream instance = %v, want management, observation and power", must)
	}
}

// Every row the catalog says an end may be on has the one word a person (and
// a driver's poll) counts it by.
func TestEveryInstanceHasItsRowNoun(t *testing.T) {
	t.Parallel()
	for _, ty := range relationship.Catalog() {
		for _, i := range append(ty.UpstreamInstances, ty.DownstreamInstances...) {
			if relationship.RowNoun(i) == "" {
				t.Errorf("%s names %q, which has no row noun", ty.Name, i)
			}
		}
	}
	for instances, want := range map[string]string{"outlets": "outlet", "supplies": "supply", "ports": "port", "card-slots": "card slot", "doors": ""} {
		if got := relationship.RowNoun(instances); got != want {
			t.Errorf("RowNoun(%q) = %q, want %q", instances, got, want)
		}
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
		"an unknown behavior":              {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: teleports }]\n", "unknown behavior"},
		"explains with no scope":           {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: explains }]\n", "explains takes scopes"},
		"an unheld extra column":           {"freshness: next_poll\n", "freshness: next_poll\n    extra_columns: [colour]\n", "no table can hold"},
		"a location end":                   {"downstream_kinds: [system]", "downstream_kinds: [location]", "want component or system"},
		"an unknown permission":            {"upstream_permission: update", "upstream_permission: admin", "want read or update"},
		"an unknown on-delete":             {"upstream: removed", "upstream: shrugs", "want removed"},
		"an unknown freshness":             {"freshness: next_poll", "freshness: eventually", "freshness"},
		"an unknown field":                 {"freshness: next_poll\n", "freshness: next_poll\n    colour: blue\n", "colour"},
		"a required instance that is none": {"freshness: next_poll\n", "freshness: next_poll\n    upstream_instance_required: true\n", "names no upstream instances"},
		"an instance with no noun":         {"freshness: next_poll\n", "freshness: next_poll\n    upstream_instances: [doors]\n", "no row noun"},
		"a limit below one":                {"freshness: next_poll\n", "freshness: next_poll\n    per_downstream: 0\n", "below one"},
		"a type name of two words":         {"name: observation", "name: observed-by", "one lower-case word"},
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
		"'management'::text AS relationship_type",
		"FROM public.management_relationship r\n  WHERE r.ended_at IS NULL",
		"'signal'::text AS relationship_type",
		"r.carries",
		"NULL::text AS carries",
		"NULL::uuid AS key_id",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("view select lacks %q:\n%s", want, sql)
		}
	}
}
