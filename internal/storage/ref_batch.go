package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// refIDsMany looks up many references in one table at once. For each it gives
// the ids of the rows it names, as loadByRef does for one. A reference can be a
// uuid, a dotted address or a bare name, and several rows may share a bare name.
// One that names nothing has no ids. A longer address takes more queries; more
// references do not.
//
// It does not look at what the caller may see. The caller of this function must
// drop the ids outside its scope before it says anything about them.
func refIDsMany(ctx context.Context, q querier, tbl scopeTable, refs []string) (map[string][]string, error) {
	out := map[string][]string{}
	var ids, names []string
	walks := map[string]*Address{}
	for _, ref := range distinctIDs(refs) {
		if isUUID(ref) {
			ids = append(ids, strings.ToLower(ref))
			continue
		}
		addr, err := ParseAddress(ref)
		if err != nil {
			continue
		}
		if addr == nil {
			names = append(names, ref)
			continue
		}
		if kind, ok := addressKindTable(addr.Kind); ok && kind == tbl {
			walks[ref] = addr
		}
	}
	if len(ids) > 0 {
		found := map[string]bool{}
		if err := refRowsMany(ctx, q, `select id::text, '', '' from `+string(tbl)+` where id = any($1::uuid[])`, func(id, _, _ string) {
			found[id] = true
		}, ids); err != nil {
			return nil, err
		}
		for _, ref := range refs {
			if id := strings.ToLower(ref); isUUID(ref) && found[id] {
				out[ref] = []string{id}
			}
		}
	}
	if len(names) > 0 {
		if err := refRowsMany(ctx, q, `select id::text, name, '' from `+string(tbl)+` where name = any($1::text[]) order by id`, func(id, name, _ string) {
			out[name] = append(out[name], id)
		}, names); err != nil {
			return nil, err
		}
	}
	if len(walks) == 0 {
		return out, nil
	}

	// Every address takes its first step at once, then its second, and so on:
	// down the location tree, then across to tbl, then down tbl's own tree.
	at := map[string]string{} // where each address has got to; absent, it named nothing
	for ref := range walks {
		at[ref] = ""
	}
	step := func(sql string, seg func(*Address) (string, bool)) error {
		var from, names []string
		waiting := map[[2]string][]string{}
		for ref, id := range at {
			if name, ok := seg(walks[ref]); ok {
				key := [2]string{id, name}
				if waiting[key] == nil {
					from, names = append(from, id), append(names, name)
				}
				waiting[key] = append(waiting[key], ref)
				delete(at, ref)
			}
		}
		if len(names) == 0 {
			return nil
		}
		return refRowsMany(ctx, q, sql, func(id, name, above string) {
			for _, ref := range waiting[[2]string{above, name}] {
				at[ref] = id
			}
		}, from, names)
	}
	// The three lookups of resolvePath's walk, for many (above, name) pairs. A
	// root's above is empty.
	const wanted = ` join unnest($1::text[], $2::text[]) w(above, name) on t.name = w.name and `
	root := func(tbl scopeTable) string {
		return `select t.id::text, w.name, w.above from ` + string(tbl) + ` t` + wanted + tbl.parentOf("t") + ` is null and w.above = ''`
	}
	child := func(tbl scopeTable) string {
		return `select t.id::text, w.name, w.above from ` + string(tbl) + ` t` + wanted + tbl.parentOf("t") + ` = nullif(w.above, '')::uuid`
	}
	// Two arms, so each is an equality its unique index answers.
	placed := `select t.id::text, w.name, w.above from ` + string(tbl) + ` t` + wanted + tbl.parentOf("t") + ` is null and t.location_id = nullif(w.above, '')::uuid
		union all
		select t.id::text, w.name, w.above from ` + string(tbl) + ` t` + wanted + tbl.parentOf("t") + ` is null and t.location_id is null and w.above = ''`
	depth := func(part func(*Address) []string) int {
		n := 0
		for _, a := range walks {
			n = max(n, len(part(a)))
		}
		return n
	}
	segment := func(part func(*Address) []string, i int) func(*Address) (string, bool) {
		return func(a *Address) (string, bool) {
			if segs := part(a); i < len(segs) {
				return segs[i], true
			}
			return "", false
		}
	}
	rootPart, tailPart := func(a *Address) []string { return a.Root }, func(a *Address) []string { return a.Tail }
	for i := range depth(rootPart) {
		sql := child(locationTable)
		if i == 0 {
			sql = root(locationTable)
		}
		if err := step(sql, segment(rootPart, i)); err != nil {
			return nil, err
		}
	}
	for i := range depth(tailPart) {
		sql := child(tbl)
		if i == 0 {
			sql = placed
		}
		if err := step(sql, segment(tailPart, i)); err != nil {
			return nil, err
		}
	}
	for ref, id := range at {
		if id != "" {
			out[ref] = []string{id}
		}
	}
	return out, nil
}

// refRowsMany runs one lookup query and calls row for each row it returns.
func refRowsMany(ctx context.Context, q querier, sql string, row func(id, name, above string), args ...[]string) error {
	in := make([]any, len(args))
	for i, a := range args {
		in[i] = a
	}
	rows, err := q.Query(ctx, sql, in...)
	if err != nil {
		return fmt.Errorf("storage: resolve references: %w", err)
	}
	var id, name, above string
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &above}, func() error { row(id, name, above); return nil }); err != nil {
		return fmt.Errorf("storage: resolve references: %w", err)
	}
	return nil
}

// allRefIDs lists every id refIDsMany found, each one once.
func allRefIDs(found map[string][]string) []string {
	var out []string
	for _, ids := range found {
		out = append(out, ids...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
