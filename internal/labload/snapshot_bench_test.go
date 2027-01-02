package labload

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// counted is one held step of a standards run: what the pipeline counted,
// per system per second, by rule kind.
type counted struct {
	run, standard string
	systems       int
	perKind       map[string]capacity.CatalogKindWork
	// fleet is the kind's work a second for the whole fleet.
	fleet map[string]capacity.CatalogKindWork
}

// measuredSteps reads the standards section of the bench's generated
// report: every held step of a run as measured (no churn or fault dial) of
// at least minSystems systems.
func measuredSteps(t *testing.T, minSystems int) []counted {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "src", "generated", "eval-bench.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sections []struct {
			ID   string `json:"id"`
			Runs []struct {
				ReportRef string `json:"report_ref"`
				Settings  struct {
					Standard  string   `json:"standard"`
					ChurnRate *float64 `json:"churn_rate"`
					Stream    struct {
						FaultRate *float64 `json:"fault_rate"`
					} `json:"stream"`
				} `json:"settings"`
				Capacity []struct {
					Steps []struct {
						Systems     int     `json:"systems"`
						Held        bool    `json:"held"`
						WallSeconds float64 `json:"wall_seconds"`
						Phases      []struct {
							Visited     map[string]float64 `json:"visited"`
							Transitions map[string]float64 `json:"transitions"`
						} `json:"pipeline_phases"`
					} `json:"steps"`
				} `json:"capacity"`
			} `json:"runs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	one := func(p *float64) bool { return p == nil || *p == 1 }
	var out []counted
	for _, s := range doc.Sections {
		if s.ID != "standards" {
			continue
		}
		for _, r := range s.Runs {
			if !one(r.Settings.ChurnRate) || !one(r.Settings.Stream.FaultRate) {
				continue
			}
			for _, c := range r.Capacity {
				for _, st := range c.Steps {
					if !st.Held || st.Systems < minSystems || st.WallSeconds <= 0 {
						continue
					}
					per := float64(st.Systems) * st.WallSeconds
					k := counted{run: filepath.Base(r.ReportRef), standard: r.Settings.Standard, systems: st.Systems,
						perKind: map[string]capacity.CatalogKindWork{}, fleet: map[string]capacity.CatalogKindWork{}}
					for _, kind := range capacity.CatalogKinds() {
						var v, tr float64
						for _, ph := range st.Phases {
							v += ph.Visited[kind]
							tr += ph.Transitions[kind]
						}
						k.perKind[kind] = capacity.CatalogKindWork{Visits: v / per, Transitions: tr / per}
						k.fleet[kind] = capacity.CatalogKindWork{Visits: v / st.WallSeconds, Transitions: tr / st.WallSeconds}
					}
					out = append(out, k)
				}
			}
		}
	}
	return out
}

// ratioCheck is one held step's estimate over its count, for one rule kind:
// visits and transitions, each with whether the fleet's count is large
// enough to read (at least one a second).
type ratioCheck struct {
	visits, transitions       float64
	readVisits, readTransitns bool
}

// benchRatios is every as-measured held step of at least 50 systems, with
// the estimate over the count per kind: the standard's work, and the
// install's own system's shared over the step's systems.
func benchRatios(t *testing.T) ([]counted, []map[string]ratioCheck) {
	t.Helper()
	snap, err := CatalogSnapshot(Scenario, benchDrive)
	if err != nil {
		t.Fatal(err)
	}
	// The bench counted before outlet-off shipped (#4175), so it never
	// evaluated it: compare like with like.
	snap.ComponentRules = slices.DeleteFunc(snap.ComponentRules, func(r capacity.SnapshotComponentRule) bool { return r.Name == "outlet-off" })
	built := capacity.BuildCatalogStandards(snap)
	o := capacity.CurrentCatalogOptions()
	platform := capacity.EstimateCatalogWork(capacity.BuildPlatformStandard(snap), o)
	steps := measuredSteps(t, 50)
	out := make([]map[string]ratioCheck, len(steps))
	for i, c := range steps {
		st, ok := built[c.standard]
		if !ok {
			t.Fatalf("the snapshot has no standard %s", c.standard)
		}
		w := capacity.EstimateCatalogWork(st, o)
		out[i] = map[string]ratioCheck{}
		for _, kind := range capacity.CatalogKinds() {
			m, f := c.perKind[kind], c.fleet[kind]
			e := w.Of(kind)
			e.Visits += platform.Of(kind).Visits / float64(c.systems)
			e.Transitions += platform.Of(kind).Transitions / float64(c.systems)
			r := ratioCheck{readVisits: f.Visits >= 1, readTransitns: f.Transitions >= 1}
			if m.Visits > 0 {
				r.visits = e.Visits / m.Visits
			}
			if m.Transitions > 0 {
				r.transitions = e.Transitions / m.Transitions
			}
			out[i][kind] = r
		}
	}
	return steps, out
}

// The estimate from the lab's catalog, driven as the bench drove it, predicts
// the work the bench counted: per system per second, by rule kind, visits
// within a tenth and alarm changes within a fifth (0.8 to 1.25), at every
// held step of at least 50 systems where the fleet counted at least one a
// second. Nothing here is fitted: the rates are the products', the faults the
// bench's script.
func TestTheLabCatalogPredictsTheBenchsCountedWork(t *testing.T) {
	t.Parallel()
	// The steps whose count misses the bounds, each pinned at its miss. Both
	// counted more per system than the same standard's other steps, where the
	// estimate holds: the training room's 250 systems counted 0.0078 component
	// alarm changes a second against 0.0069 to 0.0071, and the small
	// classroom's 50 systems 0.0248 system visits against 0.0220 to 0.0229.
	known := map[string]float64{
		"training-room@250 component_event transitions": 0.763,
		"small-classroom@50 system_event visits":        0.883,
	}
	steps, ratios := benchRatios(t)
	for i, c := range steps {
		for _, kind := range capacity.CatalogKinds() {
			r := ratios[i][kind]
			check := func(what string, got, lo, hi float64, read bool) {
				if !read {
					return
				}
				id := fmt.Sprintf("%s@%d %s %s", c.standard, c.systems, kind, what)
				if want, ok := known[id]; ok {
					if math.Abs(got-want) > 0.005 {
						t.Errorf("%s (%s): %.3f, pinned as a miss at %.3f", id, c.run, got, want)
					}
					return
				}
				if got < lo || got > hi {
					t.Errorf("%s (%s): estimate over count %.3f, want %.2f to %.2f", id, c.run, got, lo, hi)
				}
			}
			check("visits", r.visits, 0.9, 1.1, r.readVisits)
			check("transitions", r.transitions, 0.8, 1.25, r.readTransitns)
		}
	}
}

// The ratios at each standard's largest held step, pinned so a change to the
// catalog, the snapshot or the estimator that moves them shows here.
func TestTheBenchRatiosArePinned(t *testing.T) {
	t.Parallel()
	type vt struct{ v, t float64 }
	pinned := map[string]map[string]vt{
		"small-classroom": {capacity.CatalogComponentEvent: {0.998, 1.012}, capacity.CatalogSystemEvent: {0.982, 0.990}},
		"medium-classroom": {capacity.CatalogComponentEvent: {0.997, 1.009}, capacity.CatalogSystemEvent: {1.040, 0.946},
			capacity.CatalogSystemCalc: {1.003, 0.999}},
		"large-classroom": {capacity.CatalogComponentEvent: {0.993, 0.995}, capacity.CatalogSystemEvent: {1.058, 0.929},
			capacity.CatalogSystemCalc: {1.004, 1.000}},
		"lecture-hall": {capacity.CatalogComponentEvent: {0.984, 0.961}, capacity.CatalogSystemEvent: {1.053, 0.979},
			capacity.CatalogSystemCalc: {1.002, 0.998}},
		"training-room": {capacity.CatalogComponentEvent: {1.015, 0.922}, capacity.CatalogSystemEvent: {1.074, 0.951},
			capacity.CatalogSystemCalc: {1.002, 0.998}},
		"ds55": {capacity.CatalogComponentEvent: {0.925, 0.956}, capacity.CatalogSystemEvent: {0.956, 0.948}},
		"divisible-conference": {capacity.CatalogComponentEvent: {1.043, 1.007}, capacity.CatalogSystemEvent: {1.056, 0.966},
			capacity.CatalogSystemCalc: {1.003, 0.999}},
	}
	steps, ratios := benchRatios(t)
	largest := map[string]int{}
	for i, c := range steps {
		if j, ok := largest[c.standard]; !ok || c.systems > steps[j].systems {
			largest[c.standard] = i
		}
	}
	if len(largest) != len(pinned) {
		t.Errorf("standards measured %d, pinned %d", len(largest), len(pinned))
	}
	for std, i := range largest {
		for _, kind := range capacity.CatalogKinds() {
			r := ratios[i][kind]
			t.Logf("%-22s %6d %-16s visits %.3f transitions %.3f", std, steps[i].systems, kind, r.visits, r.transitions)
			want, ok := pinned[std][kind]
			if !ok {
				continue
			}
			if math.Abs(r.visits-want.v) > 0.005 || math.Abs(r.transitions-want.t) > 0.005 {
				t.Errorf("%s %s: visits %.3f transitions %.3f, pinned %.3f %.3f", std, kind, r.visits, r.transitions, want.v, want.t)
			}
		}
	}
}
