package build

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The simulator says component, never device (#2860). The glossary's managed
// noun is component, and a reader should not have to map a second word onto
// it, so the simulator's own Go vocabulary (package names, import paths,
// identifiers and comments under sim/, cmd/familygen and cmd/simgen) uses
// component, simulated component and family.
//
// What stays: a simulated product's own wire API. A fake vendor's
// GET /api/devices, a JSON key "devices", an SNMP or CLI line, a webhook name
// are string literals, which this guard does not read, so they pass by
// construction. A comment may quote the same vocabulary: a word of a comment
// that is quoted, backticked, or joined to / _ or . (a route, a key, an
// event name) is the product's token and is not a finding. Any other
// identifier or comment that must say device is listed in
// simVocabularyAllowlist with its reason.

// simVocabularyDirs are the trees the guard walks, relative to the repo root.
var simVocabularyDirs = []string{"sim", filepath.Join("cmd", "familygen"), filepath.Join("cmd", "simgen")}

// simVocabularyAllowlist is the explicit exception list: "<repo path>|<name>"
// for an identifier, or "<repo path>|comment|<text it contains>" for a
// comment. Each entry carries the reason, and the list stays small: a real
// exception names a product's wire vocabulary, never the simulated thing.
var simVocabularyAllowlist = map[string]string{}

var deviceWord = regexp.MustCompile(`(?i)device`)

// wireJoin marks a comment word that is a product's token, not prose.
const wireJoin = "/_."

// commentProseDevice reports whether a comment says device as prose: a word
// that holds the letters and is not quoted, backticked, or a wire token.
func commentProseDevice(text string) bool {
	text = regexp.MustCompile("`[^`]*`").ReplaceAllString(text, " ")
	text = regexp.MustCompile(`"[^"]*"`).ReplaceAllString(text, " ")
	for _, w := range strings.Fields(text) {
		w = strings.Trim(w, ",;:()[]{}!?'.")
		if !deviceWord.MatchString(w) || strings.ContainsAny(w, wireJoin) {
			continue
		}
		return true
	}
	return false
}

// suggestComponent says what to write instead of a name that holds device.
func suggestComponent(s string) string {
	r := strings.NewReplacer("Devices", "Components", "devices", "components", "Device", "Component", "device", "component", "DEVICE", "COMPONENT")
	return r.Replace(s)
}

// simVocabularyFindings lists every place under the simulator's Go source that
// says device for the simulated thing, as file:line messages naming the word
// to use instead.
func simVocabularyFindings(root string) ([]string, error) {
	var found []string
	allowed := func(rel, key string) bool { _, ok := simVocabularyAllowlist[rel+"|"+key]; return ok }
	add := func(fset *token.FileSet, pos token.Pos, rel, msg string) {
		found = append(found, rel+":"+strconv.Itoa(fset.Position(pos).Line)+": "+msg)
	}
	visit := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			return perr
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if deviceWord.MatchString(p) && !allowed(rel, p) {
				add(fset, imp.Pos(), rel, "import path "+strconv.Quote(p)+": say "+suggestComponent(p))
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || !deviceWord.MatchString(id.Name) || allowed(rel, id.Name) {
				return true
			}
			add(fset, id.Pos(), rel, "identifier "+id.Name+": say "+suggestComponent(id.Name))
			return true
		})
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if !commentProseDevice(c.Text) {
					continue
				}
				ok := false
				for k := range simVocabularyAllowlist {
					if parts := strings.SplitN(k, "|", 3); len(parts) == 3 && parts[0] == rel && parts[1] == "comment" && strings.Contains(c.Text, parts[2]) {
						ok = true
					}
				}
				if !ok {
					first := strings.TrimSpace(strings.SplitN(c.Text, "\n", 2)[0])
					add(fset, c.Pos(), rel, "comment says device: say component (simulated component) in "+strconv.Quote(first))
				}
			}
		}
		return nil
	}
	for _, dir := range simVocabularyDirs {
		start := filepath.Join(root, dir)
		if _, err := os.Stat(start); os.IsNotExist(err) {
			continue
		}
		if err := filepath.Walk(start, visit); err != nil {
			return nil, err
		}
	}
	sort.Strings(found)
	return found, nil
}

// TestSimulatorSaysComponentNotDevice fails when device or devices returns to
// the simulator's package names, import paths, identifiers or comments.
func TestSimulatorSaysComponentNotDevice(t *testing.T) {
	found, err := simVocabularyFindings(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Errorf("the simulator says component, never device (#2860); a simulated product's own wire vocabulary lives in string literals, or in simVocabularyAllowlist with a reason:\n  %s", strings.Join(found, "\n  "))
	}
}

// The guard sees each way the word comes back, and passes a product's wire
// vocabulary in literals and quoted comment tokens.
func TestSimVocabularyGuardSeesWhatItGuards(t *testing.T) {
	write := func(root, rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clean := t.TempDir()
	write(clean, "sim/component/lamp/lamp.go", "package lamp\n\n"+
		"import \"net/http\"\n\n"+
		"// Lamp is a simulated component. Its route is GET /api/devices, its key is\n"+
		"// \"devices\" and its event is device.status.changed; `device_id` names the row.\n"+
		"type Lamp struct{ ID string }\n\n"+
		"func (Lamp) Serve(w http.ResponseWriter, _ *http.Request) {\n"+
		"\t_, _ = w.Write([]byte(`{\"devices\":[{\"device_id\":\"1\"}]}`))\n}\n")
	write(clean, "internal/other/other.go", "package other\n\ntype Device struct{}\n") // outside the simulator: not the guard's
	if got, err := simVocabularyFindings(clean); err != nil || len(got) != 0 {
		t.Fatalf("a component tree with wire strings: %v, %v", got, err)
	}
	for name, file := range map[string][2]string{
		"a Device type":         {"sim/engine.go", "package sim\n\ntype Device struct{}\n"},
		"an unexported ident":   {"sim/engine.go", "package sim\n\nfunc newTestDevice() {}\n"},
		"a field":               {"sim/engine.go", "package sim\n\ntype S struct{ devices []int }\n"},
		"a sim/device import":   {"sim/engine.go", "package sim\n\nimport _ \"example.com/omniglass/sim/device\"\n"},
		"a device package":      {"sim/device/lamp.go", "package device\n"},
		"a hyphenated comment":  {"sim/engine.go", "package sim\n\n// A per-device seed.\nfunc F() {}\n"},
		"a comment":             {"sim/engine.go", "package sim\n\n// A simulated device answers here.\nfunc F() {}\n"},
		"the generator":         {"cmd/familygen/main.go", "package main\n\nfunc deviceDirs() {}\n"},
		"the simulation scribe": {"cmd/simgen/main.go", "package main\n\n// walkDevices lists them.\nfunc main() {}\n"},
	} {
		root := t.TempDir()
		write(root, file[0], file[1])
		got, err := simVocabularyFindings(root)
		if err != nil || len(got) == 0 {
			t.Errorf("%s: findings %v (%v), want it caught", name, got, err)
			continue
		}
		if !strings.Contains(strings.Join(got, "\n"), "omponent") || !strings.Contains(got[0], ".go:") {
			t.Errorf("%s: finding %q must name file:line and component", name, got[0])
		}
	}
}
