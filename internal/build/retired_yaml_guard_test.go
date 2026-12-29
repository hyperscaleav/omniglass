package build

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// profileLoader is the one package under sim/ that reads YAML: the loader of
// simulation profiles (ADR-4178).
const profileLoader = "sim/profile"

// retiredYAMLFindings is every path in a repo tree that brings the simulator's
// earlier YAML, whose behavior was in templates, back (#2837). A simulated
// device is a Go family (sim/component/<family>) or a simulation profile, one
// file under internal/labcatalog/profiles that names Go blocks for its behavior
// (ADR-4178). So the tree holds, under sim/ and internal/simfamilygen/:
//
//   - no YAML file: a profile, a surface fragment, a schema or a fixture of one;
//   - no response or behavior template (*.gotempl, *.gotmpl);
//   - no sim/profiles package, the embed of both;
//   - no import of the YAML decoder but in the one profile loader, sim/profile
//     (not a package under it): a second format, or a second way in.
//
// A simulated device's web page is html/template markup embedded in its own
// package (*.html), which is neither.
func retiredYAMLFindings(root string) ([]string, error) {
	var found []string
	visit := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if rel == "sim/profiles" {
				found = append(found, rel+": the simulator's YAML catalog package is retired")
			}
			return nil
		}
		switch ext := strings.ToLower(filepath.Ext(path)); {
		case ext == ".yaml" || ext == ".yml":
			found = append(found, rel+": a YAML file in the simulator (a profile is a file under internal/labcatalog/profiles)")
		case strings.HasSuffix(path, ".gotempl") || strings.HasSuffix(path, ".gotmpl"):
			found = append(found, rel+": a behavior or response template (a device answers in Go)")
		case ext == ".go":
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			if strings.Contains(string(b), `"gopkg.in/yaml.v3"`) && filepath.ToSlash(filepath.Dir(rel)) != profileLoader {
				found = append(found, rel+": imports the YAML decoder (only the profile loader, "+profileLoader+", reads YAML)")
			}
		}
		return nil
	}
	for _, dir := range []string{"sim", filepath.Join("internal", "simfamilygen")} {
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

// TestNoYAMLDeviceProfileOrBehaviorTemplateReappears fails the build when YAML
// or a behavior template comes back under sim/, or a second loader appears.
func TestNoYAMLDeviceProfileOrBehaviorTemplateReappears(t *testing.T) {
	found, err := retiredYAMLFindings(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Errorf("the simulator holds no YAML and no behavior template (#2837, ADR-4178); a device is a Go family under sim/component or a profile under internal/labcatalog/profiles:\n  %s", strings.Join(found, "\n  "))
	}
}

// The guard sees each way a profile comes back, and passes a tree of Go and
// the web pages a family embeds.
func TestRetiredYAMLGuardSeesWhatItGuards(t *testing.T) {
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
	write(clean, "sim/component/lamp/lamp.go", "package lamp\n")
	write(clean, "sim/component/lamp/dashboard.html", "<html></html>\n")
	write(clean, "sim/profile/decode.go", "package profile\nimport \"gopkg.in/yaml.v3\"\n") // the one loader
	write(clean, "internal/labcatalog/profiles/lamp.yaml", "name: lamp\n")
	write(clean, "internal/seed/products.yaml", "a: b\n") // outside sim/: not the guard's
	if got, err := retiredYAMLFindings(clean); err != nil || len(got) != 0 {
		t.Fatalf("a Go-only tree: %v, %v", got, err)
	}
	for name, file := range map[string][2]string{
		"a device profile":                      {"sim/profiles/devices/lamp.yaml", "name: lamp\n"},
		"a profile under sim":                   {"sim/lamp.yml", "name: lamp\n"},
		"a behavior template":                   {"sim/component/lamp/status.json.gotempl", "{}\n"},
		"a template, other ext":                 {"sim/component/lamp/status.gotmpl", "{}\n"},
		"a YAML loader":                         {"sim/loader/load.go", "package loader\nimport \"gopkg.in/yaml.v3\"\n"},
		"a loader beside the loader":            {"sim/profile/page/load.go", "package page\nimport \"gopkg.in/yaml.v3\"\n"},
		"a profile beside its loader":           {"sim/profile/lamp.yaml", "name: lamp\n"},
		"a profile beside the family generator": {"internal/simfamilygen/families.yaml", "a: b\n"},
	} {
		root := t.TempDir()
		write(root, file[0], file[1])
		if got, err := retiredYAMLFindings(root); err != nil || len(got) == 0 {
			t.Errorf("%s: findings %v (%v), want it caught", name, got, err)
		}
	}
}
