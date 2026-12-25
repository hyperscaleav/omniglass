package seed_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
)

// realBrand matches the manufacturers the boot seed used to ship (#658). The
// seed is upserted into every operator's database, so a real company named
// here reads as an affiliation nobody chose; the catalog is fictional (the
// omniglass-lab brand universe) and this guard keeps it that way the next time
// a realistic-sounding example is wanted. Operators may still type any of these
// as their own data; only what the platform ships is held to the rule.
var realBrand = regexp.MustCompile(`(?i)\b(crestron|biamp|qsc|shure|cisco|extron|sony|samsung)\b`)

// shippedSeedFiles is every file in this package except the tests, which is
// what the binary embeds plus the code that loads it.
func shippedSeedFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read seed dir: %v", err)
	}
	var files []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if strings.HasSuffix(n, ".yaml") || strings.HasSuffix(n, ".go") {
			files = append(files, n)
		}
	}
	if len(files) == 0 {
		t.Fatal("no seed files found; the guard would pass vacuously")
	}
	return files
}

func TestRealBrandMatcher(t *testing.T) {
	for _, s := range []string{"Crestron TSS-1070", "vendor_id: cisco", "a Samsung QM55", "label: QSC"} {
		if !realBrand.MatchString(s) {
			t.Errorf("realBrand misses %q", s)
		}
	}
	// Word-bounded: a fictional name that merely contains a brand's letters passes.
	for _, s := range []string{"Boreal", "a Kestrel codec", "francisco", "sonya"} {
		if realBrand.MatchString(s) {
			t.Errorf("realBrand flags %q", s)
		}
	}
}

func TestSeedNamesNoRealCompany(t *testing.T) {
	for _, f := range shippedSeedFiles(t) {
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if m := realBrand.FindString(line); m != "" {
				t.Errorf("%s:%d names the real company %q; the shipped seed uses the fictional catalog (#658)", f, i+1, m)
			}
		}
	}
}

// labNames is every name the lab's catalog owns (ADR-3250): each vendor's
// name and the first word of its label, each product's and driver's name. It
// is read from the lab catalog itself, so a brand the lab adds is guarded the
// day it lands.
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

// TestSeedShipsNoLabBrand: the boot seed ships what every install needs and
// nothing of the lab's fictional brand universe (ADR-3250). A lab writes its
// vendors, products and drivers as local rows (internal/labcatalog); naming
// one here would plant it in every production install again. A component type
// may share a lab product's name where its own row declares it: the lab's
// booking-service is a booking-service (#3756), and the type is no brand.
func TestSeedShipsNoLabBrand(t *testing.T) {
	var alts []string
	for _, n := range labNames(t) {
		alts = append(alts, regexp.QuoteMeta(n))
	}
	typeRow := regexp.MustCompile(`^  - id: `)
	lab := regexp.MustCompile(`(?i)(^|[^a-z0-9-])(` + strings.Join(alts, "|") + `)($|[^a-z0-9-])`)
	for _, f := range shippedSeedFiles(t) {
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if f == "component_types.yaml" && typeRow.MatchString(line) {
				continue
			}
			if m := lab.FindStringSubmatch(line); m != nil {
				t.Errorf("%s:%d names the lab's %q; the lab's catalog is internal/labcatalog's, written as local rows (ADR-3250)", f, i+1, m[2])
			}
		}
	}
}
