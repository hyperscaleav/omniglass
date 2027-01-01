package storage_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// placeWriteSQL is SQL that changes where a location, a system or a component
// sits, or which system a component is in. A table spliced in reads as `?` or
// `dyntable` (sqlTextIn).
var placeWriteSQL = []*regexp.Regexp{
	regexp.MustCompile(`(?s)\bupdate\s+(?:only\s+)?(?:location|system|component|\?|dyntable)\s+(?:(?:as\s+)?\w+\s+)?set\b(?:(?:[^w]|\Bw|w[^h])*?)\b(?:parent_id|location_id)\s*=`),
	regexp.MustCompile(`\b(?:insert\s+into|update|delete\s+from|merge\s+into)\s+(?:only\s+)?membership_relationship\b`),
}

// placeWritesAllowed are the functions that make such a write, or call one
// that does, without asking the rule of place_rights.go. Each says why no row
// that was there before can come within anyone's reach.
var placeWritesAllowed = map[string]string{
	"insertPlatformComponent":  "the server makes its own component in its own system",
	"addChildMemberTx":         "a system that fills a slot on another sits where it did",
	"unassignChildOnce":        "the same, taken out of the slot",
	"writeMemberSystem":        "a system put in another with no slot, or taken out, sits where it did",
	"endSlotSystemMemberships": "the same, when the slot goes",
	"releaseAssignment":        "the same, when a new standard has no slot for it; a component stays a member",
}

// placeFunc is a function: where its place writes are, and the calls it makes.
type placeFunc struct {
	at     string
	writes []token.Pos
	calls  map[string][]token.Pos
}

// placeFuncs reads every function of the package at dir, and in each the SQL
// that matches one of writeSQL.
func placeFuncs(t *testing.T, dir string, writeSQL []*regexp.Regexp) map[string]*placeFunc {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no source at %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	var parsed []*ast.File
	consts := map[string]ast.Expr{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, f)
		for _, decl := range f.Decls {
			if gd, ok := decl.(*ast.GenDecl); ok {
				for _, sp := range gd.Specs {
					if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Names) == len(vs.Values) {
						for i, n := range vs.Names {
							consts[n.Name] = vs.Values[i]
						}
					}
				}
			}
		}
	}
	out := map[string]*placeFunc{}
	read := func(name string, node ast.Node) {
		fn := out[name]
		if fn == nil {
			fn = &placeFunc{at: fset.Position(node.Pos()).String(), calls: map[string][]token.Pos{}}
			out[name] = fn
		}
		ast.Inspect(node, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BinaryExpr, *ast.BasicLit:
				if sql, ok := sqlTextIn(x.(ast.Expr), consts); ok {
					for _, re := range writeSQL {
						if re.MatchString(strings.ToLower(strings.ReplaceAll(sql, "%s", " ? "))) {
							fn.writes = append(fn.writes, n.Pos())
						}
					}
				}
				_, lit := n.(*ast.BasicLit)
				return !lit
			case *ast.CallExpr:
				switch f := x.Fun.(type) {
				case *ast.Ident:
					fn.calls[f.Name] = append(fn.calls[f.Name], x.Pos())
				case *ast.SelectorExpr:
					fn.calls[f.Sel.Name] = append(fn.calls[f.Sel.Name], x.Pos())
				}
			}
			return true
		})
	}
	for _, f := range parsed {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				read(d.Name.Name, d)
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
						read(vs.Names[0].Name, vs)
					}
				}
			}
		}
	}
	return out
}

// unwatched is each function that changes a place with no watch around the
// write, and each function that writes at all. A function that does not watch
// passes the duty to every function that calls it, and one that notes the new
// component it puts in a system passes them the duty to call refuseGains.
func unwatched(funcs map[string]*placeFunc, allowed map[string]string) (wrong, writers map[string]string) {
	wrong, writers = map[string]string{}, map[string]string{}
	seen := map[string]bool{}
	var check func(name string, writes []token.Pos)
	check = func(name string, writes []token.Pos) {
		fn := funcs[name]
		writers[name] = fn.at
		if _, ok := allowed[name]; ok {
			return
		}
		from, to := fn.calls["watchPlaces"], fn.calls["gained"]
		if len(from) == 1 && len(to) == 1 {
			for _, w := range writes {
				if w < from[0] || w > to[0] {
					wrong[name] = fn.at + ": it writes outside watchPlaces and gained"
				}
			}
			return
		}
		if seen[name] {
			return
		}
		seen[name] = true
		// A new component joins its system: it is noted before the write, and each
		// function that calls this one asks about all it noted.
		if noted := fn.calls["joining"]; len(noted) > 0 && !slices.ContainsFunc(writes, func(w token.Pos) bool { return w < noted[0] }) {
			for caller, c := range funcs {
				if at, asks := c.calls[name], c.calls["refuseGains"]; len(at) > 0 && (len(asks) == 0 || asks[0] < at[len(at)-1]) {
					wrong[caller] = c.at + ": it does not call refuseGains after " + name
				}
			}
			return
		}
		called := false
		for caller, c := range funcs {
			if at := c.calls[name]; len(at) > 0 && caller != name {
				called = true
				check(caller, at)
			}
		}
		if !called {
			wrong[name] = fn.at + ": it does not call watchPlaces before it writes and gained after, and no function that calls it does"
		}
	}
	for name, fn := range funcs {
		if len(fn.writes) > 0 {
			check(name, fn.writes)
		}
	}
	return wrong, writers
}

// Every write that changes where a location, a system or a component sits, or
// which system a component is in, asks the one rule of place_rights.go: it
// calls watchPlaces before the write and gained after it, or every function
// that calls it does.
func TestEveryWriteThatChangesAPlaceIsWatched(t *testing.T) {
	t.Parallel()
	wrong, writers := unwatched(placeFuncs(t, ".", placeWriteSQL), placeWritesAllowed)
	for name, why := range wrong {
		t.Errorf("%s changes a place unwatched: %s", name, why)
	}
	for _, name := range []string{"moveSystemOnce", "moveComponentOnce", "moveLocationOnce", "addMemberOnce", "removeMemberOnce", "setPrimaryMemberOnce", "assignSlotTx", "releaseSystemMembers"} {
		if writers[name] == "" {
			t.Errorf("the guard does not see that %s changes a place", name)
		}
	}
	for name := range placeWritesAllowed {
		if writers[name] == "" {
			t.Errorf("%s is allowed to change a place unwatched and changes none: take it off the list", name)
		}
	}
}

// The guard finds a write that does not ask.
func TestThePlaceGuardFindsAWriteThatDoesNotAsk(t *testing.T) {
	t.Parallel()
	wrong, _ := unwatched(placeFuncs(t, "testdata/placeguard", placeWriteSQL), nil)
	for _, name := range []string{"unasked", "outside", "callsHelper", "spliced", "joins", "makesUnasked"} {
		if wrong[name] == "" {
			t.Errorf("the guard misses %s", name)
		}
		delete(wrong, name)
	}
	for name, why := range wrong {
		t.Errorf("the guard refuses %s: %s", name, why)
	}
}

// sharedWriteSQL is SQL that deletes a component, or moves a location, a system
// or a component: a system and a location bring components with them. A delete
// that has its table spliced in is scopedDelete's, and
// the test below holds DeleteComponent, which uses it, to the same.
var sharedWriteSQL = []*regexp.Regexp{
	placeWriteSQL[0],
	regexp.MustCompile(`\bdelete\s+from\s+(?:only\s+)?component\b`),
}

// sharedWritesAllowed are the functions that make such a write without asking
// whether a component is shared, each with why none can be taken from a system
// somebody else works on.
var sharedWritesAllowed = map[string]string{
	"DeleteOutpost": "the component is the server's own record of the outpost",
}

// notAsked is each function that makes a write and does not call refuseShared or
// refuseSharedAlong before it. A function that does not ask passes the duty to
// every function that calls it.
func notAsked(funcs map[string]*placeFunc, allowed map[string]string) (wrong, writers map[string]string) {
	wrong, writers = map[string]string{}, map[string]string{}
	seen := map[string]bool{}
	var check func(name string, write token.Pos)
	check = func(name string, write token.Pos) {
		fn := funcs[name]
		writers[name] = fn.at
		if _, ok := allowed[name]; ok {
			return
		}
		for _, asks := range []string{"refuseShared", "refuseSharedAlong", "beforeComponentDelete"} {
			if at := fn.calls[asks]; len(at) > 0 && at[0] < write {
				return
			}
		}
		if seen[name] {
			return
		}
		seen[name] = true
		called := false
		for caller, c := range funcs {
			if at := c.calls[name]; len(at) > 0 && caller != name {
				called = true
				check(caller, at[0])
			}
		}
		if !called {
			wrong[name] = fn.at
		}
	}
	for name, fn := range funcs {
		if len(fn.writes) > 0 {
			check(name, fn.writes[0])
		}
	}
	return wrong, writers
}

// Every write that deletes a component, or moves one or what it sits in, asks
// first whether it is in a system the caller does not hold that right on
// (shared_components.go).
func TestEveryWriteThatDeletesOrMovesAComponentAsks(t *testing.T) {
	t.Parallel()
	funcs := placeFuncs(t, ".", sharedWriteSQL)
	if len(funcs["beforeComponentDelete"].calls["refuseShared"]) == 0 {
		t.Error("beforeComponentDelete no longer asks for the deletes that call it")
	}
	if len(funcs["DeleteComponent"].calls["beforeComponentDelete"]) == 0 {
		t.Error("DeleteComponent no longer goes through beforeComponentDelete")
	}
	wrong, writers := notAsked(funcs, sharedWritesAllowed)
	for name, at := range wrong {
		t.Errorf("%s at %s deletes or moves a component and asks nobody whether it is shared", name, at)
	}
	for _, name := range []string{"moveSystemOnce", "moveComponentOnce", "moveLocationOnce"} {
		if writers[name] == "" {
			t.Errorf("the guard does not see that %s moves components", name)
		}
	}
	for name := range sharedWritesAllowed {
		if writers[name] == "" {
			t.Errorf("%s is on the list and makes no such write: take it off", name)
		}
	}
	unasked, _ := notAsked(placeFuncs(t, "testdata/placeguard", sharedWriteSQL), nil)
	if unasked["unasked"] == "" {
		t.Error("the guard misses a write that does not ask")
	}
}
