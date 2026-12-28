package storage_test

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// auditRowsFor is the audit rows ListAuditLog returns for one resource filter
// and one resource id, as "resource/current_resource/verb", oldest first.
func auditRowsFor(t *testing.T, gw storage.Gateway, resource, id string) []string {
	t.Helper()
	rows, err := gw.ListAuditLog(t.Context(), storage.AuditFilter{Resource: resource, Limit: 500}, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range rows {
		if e.ResourceID == id {
			out = append(out, e.Resource+"/"+e.CurrentResource+"/"+e.Verb)
		}
	}
	slices.Reverse(out)
	return out
}

// TestRuleAuditNamesForward proves every rule kind audits under its catalog's
// name and a binding under the catalog's name and _binding (#3224, "new names
// forward"), while a row written before the rename keeps its old name and
// still reads in the same list: the resource filter takes either spelling,
// and each row says the name its kind goes by now.
func TestRuleAuditNamesForward(t *testing.T) {
	t.Parallel()
	r := newEventBindRig(t)
	gw, conn := r.f.gw, r.f.conn
	old := func(resource, id, verb, image string) {
		t.Helper()
		mustExec(t, conn, `insert into audit_log (verb, resource, resource_id, new) values ('`+verb+`', '`+resource+`', '`+id+`', '`+image+`'::jsonb)`)
	}
	want := func(resource, id string, rows ...string) {
		t.Helper()
		if got := auditRowsFor(t, gw, resource, id); !slices.Equal(got, rows) {
			t.Errorf("audit rows for resource=%s: %q, want %q", resource, got, rows)
		}
	}

	// A component event rule: an old event_rule row, then a write today.
	r.rule("named", 0)
	rule, err := gw.GetEventRule(r.ctx, "named", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `delete from audit_log where resource_id = '`+rule.ID+`'`)
	old("event_rule", rule.ID, "create", `{"Name": "named"}`)
	if _, err := gw.RenameEventRule(r.ctx, "", "named", "renamed", r.f.all); err != nil {
		t.Fatal(err)
	}
	both := []string{"event_rule/component_event_rule/create", "component_event_rule/component_event_rule/rename"}
	want("component_event_rule", rule.ID, both...)
	want("event_rule", rule.ID, both...)

	// Its binding: an old event_rule_binding row, then a delete today.
	b := r.bind("renamed", storage.EventRuleBindingSpec{Product: r.a.Name})
	mustExec(t, conn, `delete from audit_log where resource_id = '`+b.ID+`'`)
	old("event_rule_binding", b.ID, "create", `{"Rule": "renamed"}`)
	if err := gw.DeleteEventRuleBinding(r.ctx, "", "renamed", "product:"+r.a.Name, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	both = []string{"event_rule_binding/component_event_rule_binding/create", "component_event_rule_binding/component_event_rule_binding/delete"}
	want("component_event_rule_binding", b.ID, both...)
	want("event_rule_binding", b.ID, both...)

	// A system event rule: an old standard_rule row, then a write today.
	if err := gw.UpsertStandard(r.ctx, storage.Standard{Name: "audit-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(r.ctx, "", "standard", "audit-std", storage.SystemSlotSpec{Name: "display"}); err != nil {
		t.Fatal(err)
	}
	fire, sev := `slot.display["power-state"] == "off"`, "warning"
	sys, err := createBoundRule(r.ctx, gw, "audit-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "sys-named", FireCriteria: &fire, Severity: &sev})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `delete from audit_log where resource_id = '`+sys.ID+`'`)
	old("standard_rule", sys.ID, "create", `{"Name": "sys-named"}`)
	if err := gw.DeleteSystemEventRule(r.ctx, "", "sys-named", r.f.all); err != nil {
		t.Fatal(err)
	}
	both = []string{"standard_rule/system_event_rule/create", "system_event_rule/system_event_rule/delete"}
	want("system_event_rule", sys.ID, both...)
	want("standard_rule", sys.ID, both...)
	// The old names reach no other kind's rows.
	if got := auditRowsFor(t, gw, "standard_rule", rule.ID); got != nil {
		t.Errorf("resource=standard_rule reads the component rule's rows %q", got)
	}
}

// TestCalcRuleAuditNamesForward proves the calc tiers read their history
// across the split (#3256): a row written as calc_rule before it reads under
// the tier its image's owner kind names, beside today's rows, and the old
// name reads both tiers.
func TestCalcRuleAuditNamesForward(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	got, err := r.create(avgSpec("temp-mean"))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.conn, `delete from audit_log where resource_id = '`+got.ID+`'`)
	mustExec(t, r.conn, `insert into audit_log (verb, resource, resource_id, new) values
		('create', 'calc_rule', '`+got.ID+`', '{"Name": "temp-mean", "OwnerKind": "`+rules.OwnerComponent+`"}'),
		('create', 'calc_rule', 'a-system-rule', '{"Name": "sys-mean", "OwnerKind": "`+rules.OwnerSystem+`"}')`)
	if _, err := r.gw.RenameCalcRule(r.ctx, "", "component", "temp-mean", "temp-avg", r.all); err != nil {
		t.Fatal(err)
	}
	both := []string{"calc_rule/component_calc_rule/create", "component_calc_rule/component_calc_rule/rename"}
	for _, resource := range []string{"component_calc_rule", "calc_rule"} {
		if rows := auditRowsFor(t, r.gw, resource, got.ID); !slices.Equal(rows, both) {
			t.Errorf("audit rows for resource=%s: %q, want %q", resource, rows, both)
		}
	}
	sys := []string{"calc_rule/system_calc_rule/create"}
	for _, resource := range []string{"system_calc_rule", "calc_rule"} {
		if rows := auditRowsFor(t, r.gw, resource, "a-system-rule"); !slices.Equal(rows, sys) {
			t.Errorf("audit rows for resource=%s: %q, want %q", resource, rows, sys)
		}
	}
	if rows := auditRowsFor(t, r.gw, "system_calc_rule", got.ID); rows != nil {
		t.Errorf("resource=system_calc_rule reads the component rule's rows %q", rows)
	}
}
