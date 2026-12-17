package storage

import (
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Every rule kind audits under its catalog's name and every binding under the
// catalog's name and _binding (#3224, "new names forward"). A row written
// before a rename keeps the name it was written under, since history is kept,
// so the read maps a retired name to the one its kind goes by now: the
// resource filter takes either spelling, and each row carries its current
// name, so one rule's history reads as one list across the upgrade.

// retiredAuditResources maps a retired audit resource name to the name its
// kind writes now. An identity binding became an observation relationship and
// kept its id (#3633), so its rows read as that relationship's.
var retiredAuditResources = map[string]string{
	"event_rule":         "component_event_rule",
	"event_rule_binding": "component_event_rule_binding",
	"standard_rule":      "system_event_rule",
	"identity_binding":   "relationship",
}

// retiredCalcRuleResource is the one calc rule name both tiers wrote before
// they split (#3256): which tier a row is now is its image's owner kind.
const retiredCalcRuleResource = "calc_rule"

// currentAuditResources is the names a resource filter matches, as rows read
// now: a current name is itself, a retired name the one its kind writes now,
// and calc_rule both calc tiers.
func currentAuditResources(resource string) []string {
	if resource == retiredCalcRuleResource {
		return []string{componentCalc.rule, systemCalc.rule}
	}
	if now, ok := retiredAuditResources[resource]; ok {
		return []string{now}
	}
	return []string{resource}
}

// RetiredAuditResourceNames is every retired resource name with the names a
// filter typed with it matches now (currentAuditResources): the one source a
// client resolves an old spelling from, so its filter and the server's agree.
func RetiredAuditResourceNames() map[string][]string {
	out := make(map[string][]string, len(retiredAuditResources)+1)
	for old := range retiredAuditResources {
		out[old] = currentAuditResources(old)
	}
	out[retiredCalcRuleResource] = currentAuditResources(retiredCalcRuleResource)
	return out
}

// currentAuditResourceSQL is the SQL for the name an audit row's kind goes by
// now, over the audit_log alias a: its stored name unless that name is
// retired. A calc_rule row's tier is its image's owner kind (OwnerKind, the
// field its Go struct marshaled).
func currentAuditResourceSQL(a string) string {
	retired := make([]string, 0, len(retiredAuditResources))
	for old := range retiredAuditResources {
		retired = append(retired, old)
	}
	sort.Strings(retired)
	var b strings.Builder
	b.WriteString("case " + a + ".resource")
	for _, old := range retired {
		b.WriteString(" when '" + old + "' then '" + retiredAuditResources[old] + "'")
	}
	b.WriteString(" when '" + retiredCalcRuleResource + "' then case when coalesce(" + a + ".new, " + a + ".old)->>'OwnerKind' = '" +
		rules.OwnerSystem + "' then '" + systemCalc.rule + "' else '" + componentCalc.rule + "' end")
	b.WriteString(" else " + a + ".resource end")
	return b.String()
}
