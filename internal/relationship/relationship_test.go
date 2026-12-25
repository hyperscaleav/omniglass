package relationship_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// The shipped catalog parses and holds two types, manages and schedules
// (#3633, ADR-3624).
func TestTheShippedCatalogHoldsManagesAndSchedules(t *testing.T) {
	t.Parallel()
	if got := relationship.Names(); strings.Join(got, ",") != "manages,membership,schedules" {
		t.Fatalf("catalog types = %v, want [manages schedules]", got)
	}
}

// Manages as the design's row says: manages / managed by, a component
// managing a component or a system on one of its records, key and value as
// its own columns, update on the upstream, one subject per record. It explains
// what it routes and passes values, commands and declared values on.
func TestTheShippedCatalogHoldsManages(t *testing.T) {
	t.Parallel()
	m, ok := relationship.ByName(relationship.TypeManages)
	if !ok {
		t.Fatal("no manages type")
	}
	if m.UpstreamVerb != "manages" || m.DownstreamVerb != "managed by" {
		t.Errorf("verbs = %q / %q", m.UpstreamVerb, m.DownstreamVerb)
	}
	if !m.AllowsEnd("upstream", "component") || m.AllowsEnd("upstream", "system") {
		t.Errorf("upstream kinds = %v, want component only", m.UpstreamKinds)
	}
	if !m.AllowsEnd("downstream", "component") || !m.AllowsEnd("downstream", "system") {
		t.Errorf("downstream kinds = %v, want component and system", m.DownstreamKinds)
	}
	if strings.Join(m.UpstreamInstances, ",") != "records" || len(m.DownstreamInstances) != 0 {
		t.Errorf("instances = %v / %v, want records alone", m.UpstreamInstances, m.DownstreamInstances)
	}
	if m.PerUpstreamInstance == nil || *m.PerUpstreamInstance != 1 || m.PerDownstream != nil {
		t.Errorf("limits = %v / %v, want one subject per record and no limit per downstream", m.PerUpstreamInstance, m.PerDownstream)
	}
	if strings.Join(m.ExtraColumns, ",") != "key,value" || m.UpstreamPermission != relationship.PermissionUpdate {
		t.Errorf("extra columns %v, upstream permission %q", m.ExtraColumns, m.UpstreamPermission)
	}
	if m.OnDelete.Upstream != relationship.OnDeleteRemoved || m.OnDelete.Downstream != relationship.OnDeleteRemoved {
		t.Errorf("on delete = %+v", m.OnDelete)
	}
	if m.QuorumAllowed || !m.FillsSlots || !m.Proposals || m.Freshness != "upstream_record" {
		t.Errorf("quorum %v fills %v proposals %v freshness %q", m.QuorumAllowed, m.FillsSlots, m.Proposals, m.Freshness)
	}
	for _, b := range []string{relationship.BehaviorExplains, relationship.BehaviorRoutesValues, relationship.BehaviorRoutesCommands, relationship.BehaviorRoutesDeclaredValues} {
		if !m.Has(b) {
			t.Errorf("manages lacks %s: %+v", b, m.Behaviors)
		}
	}
	for _, b := range m.Behaviors {
		if b.Name == relationship.BehaviorExplains && strings.Join(b.Scopes, ",") != "routed_values,sent_commands,slot_fill" {
			t.Errorf("explains scopes = %v, want routed_values, sent_commands and slot_fill", b.Scopes)
		}
	}
	if m.Table() != "manages_relationship" {
		t.Errorf("table = %q", m.Table())
	}
}

// Schedules is bare: a component's calendar record placed on a system, rows
// and history only. It routes the booking values and explains nothing.
func TestTheShippedCatalogHoldsABareSchedules(t *testing.T) {
	t.Parallel()
	s, ok := relationship.ByName(relationship.TypeSchedules)
	if !ok {
		t.Fatal("no schedules type")
	}
	if s.UpstreamVerb != "schedules" || s.DownstreamVerb != "scheduled by" {
		t.Errorf("verbs = %q / %q", s.UpstreamVerb, s.DownstreamVerb)
	}
	if strings.Join(s.UpstreamKinds, ",") != "component" || strings.Join(s.DownstreamKinds, ",") != "system" {
		t.Errorf("kinds = %v / %v, want a component scheduling a system", s.UpstreamKinds, s.DownstreamKinds)
	}
	if strings.Join(s.UpstreamInstances, ",") != "records" || s.PerUpstreamInstance == nil || *s.PerUpstreamInstance != 1 {
		t.Errorf("instances = %v, limit %v", s.UpstreamInstances, s.PerUpstreamInstance)
	}
	if strings.Join(s.ExtraColumns, ",") != "key,value" || s.UpstreamPermission != relationship.PermissionUpdate {
		t.Errorf("extra columns %v, upstream permission %q", s.ExtraColumns, s.UpstreamPermission)
	}
	if s.FillsSlots || s.Proposals || s.Freshness != "none" {
		t.Errorf("fills %v proposals %v freshness %q", s.FillsSlots, s.Proposals, s.Freshness)
	}
	if !s.Has(relationship.BehaviorRoutesValues) || len(s.Behaviors) != 1 || s.Has(relationship.BehaviorExplains) {
		t.Errorf("behaviors = %+v, want routes_values alone", s.Behaviors)
	}
	if s.Table() != "schedules_relationship" {
		t.Errorf("table = %q", s.Table())
	}
}

// A row the code cannot honor is refused at parse, naming the fault.
func TestACatalogRowTheCodeCannotHonorIsRefused(t *testing.T) {
	t.Parallel()
	base := `relationship_types:
  - name: watches
    upstream_verb: watches
    downstream_verb: watched by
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
		"an unknown behavior":          {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: teleports }]\n", "unknown behavior"},
		"explains with no scope":       {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: explains }]\n", "explains takes scopes"},
		"an unheld extra column":       {"freshness: next_poll\n", "freshness: next_poll\n    extra_columns: [colour]\n", "no table can hold"},
		"a location end":               {"downstream_kinds: [system]", "downstream_kinds: [location]", "want component or system"},
		"an unknown permission":        {"upstream_permission: update", "upstream_permission: admin", "want read or update"},
		"an unknown on-delete":         {"upstream: removed", "upstream: shrugs", "want removed"},
		"an unknown freshness":         {"freshness: next_poll", "freshness: eventually", "freshness"},
		"an unknown field":             {"freshness: next_poll\n", "freshness: next_poll\n    colour: blue\n", "colour"},
		"a limit below one":            {"freshness: next_poll\n", "freshness: next_poll\n    per_downstream: 0\n", "below one"},
		"a type name of two words":     {"name: watches", "name: watched-by", "one lower-case word"},
		"routes values for a reader":   {"upstream_permission: update", "upstream_permission: read\n    extra_columns: [key, value]\n    behaviors: [{ name: routes_values }]", "needs update on the upstream"},
		"routes values with no record": {"freshness: next_poll\n", "freshness: next_poll\n    behaviors: [{ name: routes_values }]\n", "key and value columns"},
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
		"'manages'::text AS relationship_type",
		"'component'::text AS upstream_kind",
		"r.upstream_component_id AS upstream_id",
		"CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind",
		"COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id",
		"r.key_id", "r.value",
		"FROM public.manages_relationship r\n  WHERE r.ended_at IS NULL",
		"'schedules'::text AS relationship_type",
		"'system'::text AS downstream_kind",
		"FROM public.schedules_relationship r\n  WHERE r.ended_at IS NULL",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("view select lacks %q:\n%s", want, sql)
		}
	}
}

// Every type that routes values is one source of records: the union names each
// row's type and gives a missing end column as null, so one read finds a
// record whichever type it is on.
func TestTheRecordRowsAreEveryTypeThatRoutesValues(t *testing.T) {
	t.Parallel()
	sql := relationship.RecordRowsSQL(relationship.Catalog())
	for _, want := range []string{
		"select 'manages'::text as relationship_type, id, upstream_component_id, downstream_component_id, downstream_system_id, key_id, value, created_at, ended_at from public.manages_relationship",
		" union all ",
		"select 'schedules'::text as relationship_type, id, upstream_component_id, null::uuid as downstream_component_id, downstream_system_id, key_id, value, created_at, ended_at from public.schedules_relationship",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("record rows lack %q:\n%s", want, sql)
		}
	}
}

// How a service relates, read with no owner in hand, is one probe per type
// that stops at its first row, never a sort over every row it has: live rows
// first, then any row, and manages before schedules.
func TestUpstreamTypeSQLProbesEachTypeInOrder(t *testing.T) {
	sql := relationship.UpstreamTypeSQL(relationship.Catalog(), "c.id")
	want := "case" +
		" when exists (select 1 from public.manages_relationship r where r.upstream_component_id = c.id and r.ended_at is null) then 'manages'" +
		" when exists (select 1 from public.schedules_relationship r where r.upstream_component_id = c.id and r.ended_at is null) then 'schedules'" +
		" when exists (select 1 from public.manages_relationship r where r.upstream_component_id = c.id) then 'manages'" +
		" when exists (select 1 from public.schedules_relationship r where r.upstream_component_id = c.id) then 'schedules'" +
		" end"
	if sql != want {
		t.Fatalf("UpstreamTypeSQL =\n%s\nwant\n%s", sql, want)
	}
	if strings.Contains(sql, "order by") {
		t.Fatal("the probe sorts the service's rows")
	}
}
