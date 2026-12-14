package relationship

import (
	"fmt"
	"sort"
	"strings"
)

// EndColumn is the column on a type's table that holds one end of one kind:
// each end is a typed pair of nullable foreign keys, <end>_component_id and
// <end>_system_id, of which a type's table carries the kinds it allows.
func EndColumn(end, kind string) string { return end + "_" + kind + "_id" }

// ViewSelect is the body of the relationship view the catalog implies: every
// type's live rows (ended_at is null), one row each, with each end as its
// kind and id, the instances, how it was made and when, and every extra
// column any type has as a nullable column (null where the type has none).
// The committed migration holds this same select; a test compares the two in
// the database, so a catalog change that moves the view fails until a new
// migration writes it.
func ViewSelect(types []Type) string {
	extras := map[string]Column{}
	for _, t := range types {
		for _, c := range t.ExtraColumns {
			extras[c] = ExtraColumns[c]
		}
	}
	names := make([]string, 0, len(extras))
	for n := range extras {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return extras[names[i]].Name < extras[names[j]].Name })

	sorted := append([]Type(nil), types...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	parts := make([]string, 0, len(sorted))
	for _, t := range sorted {
		cols := []string{
			fmt.Sprintf("'%s'::text AS relationship_type", t.Name),
			"r.id",
			endKind("upstream", t.UpstreamKinds) + " AS upstream_kind",
			endID("upstream", t.UpstreamKinds) + " AS upstream_id",
			"r.upstream_instance",
			endKind("downstream", t.DownstreamKinds) + " AS downstream_kind",
			endID("downstream", t.DownstreamKinds) + " AS downstream_id",
			"r.downstream_instance",
			"r.by",
			"r.created_at",
		}
		for _, n := range names {
			c := extras[n]
			if has(t.ExtraColumns, n) {
				cols = append(cols, "r."+c.Name)
			} else {
				cols = append(cols, fmt.Sprintf("NULL::%s AS %s", c.Type, c.Name))
			}
		}
		parts = append(parts, "SELECT "+strings.Join(cols, ",\n    ")+
			"\n  FROM public."+t.Table()+" r\n  WHERE r.ended_at IS NULL")
	}
	return strings.Join(parts, "\nUNION ALL\n")
}

func endKind(end string, kinds []string) string {
	if len(kinds) == 1 {
		return fmt.Sprintf("'%s'::text", kinds[0])
	}
	var b strings.Builder
	b.WriteString("CASE")
	for _, k := range kinds[:len(kinds)-1] {
		fmt.Fprintf(&b, " WHEN r.%s IS NOT NULL THEN '%s'::text", EndColumn(end, k), k)
	}
	fmt.Fprintf(&b, " ELSE '%s'::text END", kinds[len(kinds)-1])
	return b.String()
}

func endID(end string, kinds []string) string {
	if len(kinds) == 1 {
		return "r." + EndColumn(end, kinds[0])
	}
	cols := make([]string, len(kinds))
	for i, k := range kinds {
		cols[i] = "r." + EndColumn(end, k)
	}
	return "COALESCE(" + strings.Join(cols, ", ") + ")"
}

func has(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
