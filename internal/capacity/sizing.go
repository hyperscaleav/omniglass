package capacity

import "strings"

// SizingFromFile is the cost table the model reads, from the generated
// unit-cost file, every host class's rows (each row names its own host).
// The file names an operation by what it measures (component_event,
// driver_poll/http/30s); the model reads them under its own kinds: every
// evaluation row as "evaluation:<kind>", every driver poll as "poll". The
// database time per operation and the roles' base footprint are not in the
// file yet, so they are left missing and the model lists them as not yet
// calibrated.
func SizingFromFile(f UnitCostFile) SizingCosts {
	if len(f.Classes) == 0 {
		return SizingCosts{}
	}
	var u UnitCosts
	var work []WorkCost
	for _, c := range f.Classes {
		work = append(work, c.WorkCosts()...)
		cu := c.UnitCosts()
		u.Operations = append(u.Operations, cu.Operations...)
		u.Entities = append(u.Entities, cu.Entities...)
		u.Retention = append(u.Retention, cu.Retention...)
	}
	for i, o := range u.Operations {
		switch {
		case isEvaluationKind(o.Kind):
			u.Operations[i].Kind = "evaluation:" + o.Kind
		case strings.HasPrefix(o.Kind, "driver_poll/"):
			u.Operations[i].Kind = "poll"
		}
	}
	return SizingCosts{UnitCosts: u, Database: DatabaseCosts{State: Missing}, Work: work}
}

func isEvaluationKind(k string) bool {
	switch k {
	case "component_event", "system_event", "component_calc", "system_calc", "action_rule":
		return true
	}
	return false
}
