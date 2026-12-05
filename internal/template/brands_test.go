package template_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// labNames is every name the lab's catalog owns (ADR-3250): each vendor's
// name and its label's brand, each product's and driver's name.
func labNames(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.ToLower(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, v := range labcatalog.Vendors() {
		add(v.Name)
		add(strings.Fields(v.Label)[0])
	}
	for _, p := range labcatalog.Products() {
		add(p.Name)
	}
	for _, d := range labcatalog.Drivers() {
		add(d.Name)
	}
	if len(out) == 0 {
		t.Fatal("the lab catalog names nothing; the guard would pass vacuously")
	}
	return out
}

// TestShippedTemplatesNameNoLabBrand: the template catalog every install
// offers names nothing of the lab's fictional brand universe (ADR-3250). A
// template that pins a lab product is the lab's (internal/labcatalog), offered
// only on a lab; on any other install it could only fail.
func TestShippedTemplatesNameNoLabBrand(t *testing.T) {
	var alts []string
	for _, n := range labNames(t) {
		alts = append(alts, regexp.QuoteMeta(n))
	}
	lab := regexp.MustCompile(`(?i)(^|[^a-z0-9-])(` + strings.Join(alts, "|") + `)($|[^a-z0-9-])`)
	files, err := filepath.Glob("catalog/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("read the shipped template files: %v (%d)", err, len(files))
	}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if m := lab.FindStringSubmatch(line); m != nil {
				t.Errorf("%s:%d names the lab's %q; a template that names a lab product is the lab's (internal/labcatalog/templates, ADR-3250)", f, i+1, m[2])
			}
		}
	}
	// What the loaded catalog names, beside what its text says.
	product := map[string]bool{}
	for _, p := range labcatalog.Products() {
		product[p.Name] = true
	}
	for _, tm := range template.Shipped().List("") {
		var named []string
		switch {
		case tm.Standard != nil:
			for _, s := range tm.Standard.Slots {
				named = append(named, s.PinnedProducts...)
			}
		case tm.Component != nil:
			named = append(named, tm.Component.Product)
		case tm.System != nil:
			for _, f := range tm.System.Slots {
				named = append(named, f.Product)
			}
		}
		for _, n := range named {
			if product[n] {
				t.Errorf("shipped template %s names the lab's product %s", tm.Name, n)
			}
		}
	}
}
