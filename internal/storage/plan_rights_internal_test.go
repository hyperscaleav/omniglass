package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// TestEveryPlanScopeHasItsRight (#3306): each scope the planned create writes
// under is filled by exactly one right of the list the check reads, so a new
// one cannot be used by the write and missed by the check.
func TestEveryPlanScopeHasItsRight(t *testing.T) {
	t.Parallel()
	filled := map[string]string{}
	for _, r := range planRights {
		var sc PlanScopes
		*r.set(&sc) = scope.Set{All: true}
		v := reflect.ValueOf(sc)
		for i := range v.NumField() {
			if set, ok := v.Field(i).Interface().(scope.Set); ok && set.All {
				field := v.Type().Field(i).Name
				if other, twice := filled[field]; twice {
					t.Errorf("%s is filled by %s and by %s", field, other, r)
				}
				filled[field] = r.String()
			}
		}
	}
	typ := reflect.TypeFor[PlanScopes]()
	for i := range typ.NumField() {
		if f := typ.Field(i); f.Type == reflect.TypeFor[scope.Set]() && filled[f.Name] == "" {
			t.Errorf("PlanScopes.%s has no right in planRights: the write would use a scope the check never asks", f.Name)
		}
	}
}

// TestDocsReachTableMatchesTheRights (#3306): the identity and access page's
// "What a create needs to reach" table names the permissions the list holds,
// no more and no fewer, and says "reaches" for a location's grant exactly
// where scope.Resolve gives one that reach.
func TestDocsReachTableMatchesTheRights(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile(filepath.Join("..", "..", "docs", "src", "content", "docs", "concepts", "access", "identity-access.mdx"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(page), "#### What a create needs to reach\n")
	if !ok {
		t.Fatal("the page has no section \"What a create needs to reach\"")
	}
	documented := map[string]bool{} // permission to whether a location's grant reaches
	permission := regexp.MustCompile("`([a-z_]+:[a-z_]+)`")
	inTable := false
	for line := range strings.Lines(section) {
		if !strings.HasPrefix(line, "|") {
			if inTable {
				break
			}
			continue
		}
		inTable = true
		cells := strings.Split(line, "|")
		if len(cells) != 5 {
			t.Fatalf("a row of the table has %d cells, want 3: %s", len(cells)-2, line)
		}
		for _, m := range permission.FindAllStringSubmatch(cells[1], -1) {
			documented[m[1]] = strings.TrimSpace(cells[3]) == "reaches"
		}
	}
	for _, r := range PlanNeeds(true) {
		says, ok := documented[r.String()]
		if !ok {
			t.Errorf("the table leaves out %s, which the create needs", r)
			continue
		}
		delete(documented, r.String())
		idx := rbac.RoleIndex{"r": {ID: "r", Permissions: []string{r.String()}}}
		set := scope.Resolve([]scope.Grant{{Role: "r", ScopeKind: "location", ScopeID: "l"}}, idx, r.Resource, r.Action)
		if reaches := len(set.LocationIDs) > 0; reaches != says {
			t.Errorf("a location's grant of %s reaches the systems and components there: %v, but the table says %v", r, reaches, says)
		}
	}
	for p := range documented {
		t.Errorf("the table names %s, which the create does not need", p)
	}
}

// TestConsoleNeedsMatchTheRights (#3306): the list the console checks before it
// offers a create from a standard is the server's own, in the same order, with
// and without an address.
func TestConsoleNeedsMatchTheRights(t *testing.T) {
	t.Parallel()
	source, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "system_from_standard.ts"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(source), "export function standardSystemNeeds(")
	if !ok {
		t.Fatal("system_from_standard.ts has no standardSystemNeeds")
	}
	body, _, _ = strings.Cut(body, "\n}\n")
	line := func(after string) []string {
		t.Helper()
		_, rest, ok := strings.Cut(body, after)
		if !ok {
			t.Fatalf("standardSystemNeeds has no %q: teach this test its new shape", after)
		}
		rest, _, _ = strings.Cut(rest, "\n")
		var out []string
		for _, m := range regexp.MustCompile(`\["([a-z_]+)", "([a-z_]+)"\]`).FindAllStringSubmatch(rest, -1) {
			out = append(out, m[1]+":"+m[2])
		}
		return out
	}
	slots := line("const set: (readonly [string, string])[] = ")
	address := append(slices.Clone(slots), line("return at.address ? ")...)
	for _, c := range []struct {
		attaches bool
		console  []string
	}{{false, slots}, {true, address}} {
		var server []string
		for _, r := range PlanNeeds(c.attaches) {
			server = append(server, r.String())
		}
		if !slices.Equal(c.console, server) {
			t.Errorf("attaching %v: the console asks for %v, the server for %v", c.attaches, c.console, server)
		}
	}
}
