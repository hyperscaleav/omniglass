package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// NamedBytes is an input file and the repo path its figures cite as source.
type NamedBytes struct {
	Path string
	Data []byte
}

// Inputs are the measurements the table is built from.
type Inputs struct {
	EvalBench  NamedBytes
	DriverCost NamedBytes
	Baselines  []NamedBytes
}

// evalKinds are the rule kinds the table prices, in order. action_rule has no
// bench row yet (#3354) and reads missing until it does.
var evalKinds = []string{"component_event", "system_event", "component_calc", "system_calc", "action_rule"}

// productionCandidate is the candidate whose costs are the table's: the
// pipeline the server runs. per-mark-serial is the old evaluator, kept only as
// the bench's correctness reference, and is never a fallback.
const productionCandidate = "production"

type evalBench struct {
	HostClass struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
	} `json:"host_class"`
	Sections []struct {
		ID          string `json:"id"`
		Measurement bool   `json:"measurement"`
		Runs        []struct {
			Date        string `json:"date"`
			Measurement bool   `json:"measurement"`
			Candidates  []struct {
				Name  string `json:"name"`
				Costs []struct {
					Kind        string  `json:"kind"`
					Role        string  `json:"role"`
					Evaluations float64 `json:"evaluations"`
					Statements  float64 `json:"statements"`
					DBMs        float64 `json:"db_ms"`
					WallMs      float64 `json:"wall_ms"`
					WALBytes    float64 `json:"wal_bytes"`
				} `json:"costs"`
				Own *struct {
					OwnerMap *struct {
						BytesPerEntry float64 `json:"bytes_per_entry"`
					} `json:"owner_map"`
				} `json:"own"`
			} `json:"candidates"`
		} `json:"runs"`
	} `json:"sections"`
}

type stat struct {
	Median float64 `json:"median"`
	N      int     `json:"n"`
}

type driverCost struct {
	Host struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
	} `json:"host"`
	Date  string `json:"date"`
	Build string `json:"build"`
	Kinds []struct {
		Kind          string `json:"kind"`
		Interval      string `json:"interval"`
		MemoryPerTask *stat  `json:"memory_per_task_kib"`
		CPUPerRunMs   *stat  `json:"cpu_per_run_ms"`
	} `json:"kinds"`
}

type baseline struct {
	Inputs struct {
		Size     string `json:"size"`
		Scenario string `json:"scenario"`
	} `json:"inputs"`
	Host struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
		Build     string  `json:"build"`
	} `json:"host"`
	Figures []struct {
		Name   string  `json:"name"`
		Median float64 `json:"median"`
	} `json:"figures"`
}

// classes collects rows by host class.
type classes struct {
	by map[string]*capacity.ClassCosts
}

func (c *classes) of(cpu string, cores int, gib float64) *capacity.ClassCosts {
	g := int(math.Round(gib))
	name := fmt.Sprintf("%d cores, %d GiB, %s", cores, g, cpu)
	if cc, ok := c.by[name]; ok {
		return cc
	}
	// empty slices, not nil, so the file holds [] and a docs table maps it
	cc := &capacity.ClassCosts{Host: capacity.HostRecord{Name: name, Cores: cores, RAMBytes: int64(g) << 30},
		Operations: []capacity.OperationRow{}, Entities: []capacity.EntityRow{}, Retention: []capacity.RetentionRow{}}
	c.by[name] = cc
	return cc
}

func calibrated(v float64, source, run string) capacity.Figure {
	return capacity.Figure{Value: v, State: capacity.Calibrated, Source: source, Run: run}
}

func missing(note string) capacity.Figure {
	return capacity.Figure{State: capacity.Missing, Note: note}
}

func notApplicable(note string) capacity.Figure {
	return capacity.Figure{State: capacity.NotApplicable, Note: note}
}

// Generate builds unitcosts.json from the inputs. The same inputs give the
// same bytes.
func Generate(in Inputs) ([]byte, error) {
	cs := &classes{by: map[string]*capacity.ClassCosts{}}
	if err := addEval(cs, in.EvalBench); err != nil {
		return nil, err
	}
	if err := addDrivers(cs, in.DriverCost); err != nil {
		return nil, err
	}
	for _, b := range in.Baselines {
		if err := addBaseline(cs, b); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(cs.by))
	for n := range cs.by {
		names = append(names, n)
	}
	sort.Strings(names)
	f := capacity.UnitCostFile{GeneratedBy: capacity.UnitCostsGeneratedBy}
	for _, n := range names {
		c := cs.by[n]
		sort.SliceStable(c.Operations, func(i, j int) bool { return opLess(c.Operations[i].Kind, c.Operations[j].Kind) })
		sort.SliceStable(c.Entities, func(i, j int) bool { return c.Entities[i].Entity < c.Entities[j].Entity })
		sort.SliceStable(c.Retention, func(i, j int) bool { return c.Retention[i].Kind < c.Retention[j].Kind })
		f.Classes = append(f.Classes, *c)
	}
	return f.JSON()
}

// opLess keeps the rule kinds in their bench order and the rest by name.
func opLess(a, b string) bool {
	ia, ib := kindIndex(a), kindIndex(b)
	if ia != ib {
		return ia < ib
	}
	return a < b
}

func kindIndex(k string) int {
	for i, e := range evalKinds {
		if e == k {
			return i
		}
	}
	return len(evalKinds)
}

func addEval(cs *classes, src NamedBytes) error {
	var eb evalBench
	if err := json.Unmarshal(src.Data, &eb); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(eb.HostClass.CPU, eb.HostClass.Cores, eb.HostClass.MemoryGiB)

	// The baseline candidate's costs, from the latest single-replica
	// measurement that ran it.
	type cost struct {
		evals, stmts, db, wall, wal float64
	}
	sums := map[string]*cost{}
	run := ""
	best := ""
	for _, s := range eb.Sections {
		if s.ID != "single_replica" || !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Candidates {
				if c.Name != productionCandidate {
					continue
				}
				best, run = r.Date, s.ID+" "+r.Date+" "+c.Name
				sums = map[string]*cost{}
				for _, k := range c.Costs {
					if k.Kind == "" || (k.Role != "evaluation" && k.Role != "claim_overhead") {
						continue
					}
					x := sums[k.Kind]
					if x == nil {
						x = &cost{}
						sums[k.Kind] = x
					}
					// a kind's evaluations are counted on its evaluation rows
					// only: the claim overhead rows repeat them as a denominator.
					if k.Role == "evaluation" {
						x.evals += k.Evaluations
					}
					x.stmts += k.Statements
					x.db += k.DBMs
					x.wal += k.WALBytes
					if k.Role == "evaluation" {
						x.wall += k.WallMs
					}
				}
			}
		}
	}
	// CPU (millicores) and I/O per evaluation are not measured by the bench yet;
	// a later bench run adds them (#3353).
	const noCPU = "the bench does not measure CPU per evaluation yet; a later bench run adds it (#3353)"
	for _, kind := range evalKinds {
		row := capacity.OperationRow{Kind: kind, Millicores: missing(noCPU), IOBytes: missing("the bench does not measure I/O per evaluation yet; a later bench run adds it (#3353)")}
		x := sums[kind]
		if x == nil || x.evals == 0 {
			why := "no evaluation row for this kind in the bench report"
			if run == "" {
				why = "needs a bench run of the production pipeline"
			}
			if kind == "action_rule" {
				why = "action rules are not benched yet (#3354)"
			}
			row.Statements, row.WALBytes, row.DBMs, row.WallMs = missing(why), missing(why), missing(why), missing(why)
		} else {
			row.Statements = calibrated(x.stmts/x.evals, src.Path, run)
			row.WALBytes = calibrated(x.wal/x.evals, src.Path, run)
			row.DBMs = calibrated(x.db/x.evals, src.Path, run)
			row.WallMs = calibrated(x.wall/x.evals, src.Path, run)
		}
		cc.Operations = append(cc.Operations, row)
	}

	// The evaluation key map entry, from the latest run of any section whose
	// candidate holds the map.
	entry := missing("no candidate in the bench report holds the evaluation key map")
	best = ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Candidates {
				if c.Own != nil && c.Own.OwnerMap != nil && c.Own.OwnerMap.BytesPerEntry > 0 {
					best = r.Date
					entry = calibrated(c.Own.OwnerMap.BytesPerEntry, src.Path, s.ID+" "+r.Date+" "+c.Name)
				}
			}
		}
	}
	cc.Entities = append(cc.Entities,
		capacity.EntityRow{Entity: "evaluation_key_map_entry", RAMBytes: entry},
		capacity.EntityRow{Entity: "binding", RAMBytes: missing("the bench does not measure a binding's memory (#3353)")},
		capacity.EntityRow{Entity: "fingerprint", RAMBytes: missing("the bench does not measure a fingerprint's memory (#3353)")})
	return nil
}

func addDrivers(cs *classes, src NamedBytes) error {
	var dc driverCost
	if err := json.Unmarshal(src.Data, &dc); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(dc.Host.CPU, dc.Host.Cores, dc.Host.MemoryGiB)
	run := "build " + dc.Build + " " + dc.Date
	for _, k := range dc.Kinds {
		name := k.Kind
		if k.Interval != "" {
			name += "/" + k.Interval
		}
		op := capacity.OperationRow{Kind: "driver_poll/" + name}
		const dbNA = "a poll writes nothing itself; its samples are priced by the landing rows"
		op.Statements, op.WALBytes, op.IOBytes = notApplicable(dbNA), notApplicable(dbNA), notApplicable(dbNA)
		op.DBMs, op.WallMs = notApplicable(dbNA), notApplicable(dbNA)
		ent := capacity.EntityRow{Entity: "driver_task/" + name}
		if k.CPUPerRunMs != nil && k.CPUPerRunMs.N > 0 {
			op.Millicores = calibrated(k.CPUPerRunMs.Median, src.Path, run)
		} else {
			op.Millicores = missing("the driver sweep has no CPU figure for this kind")
		}
		if k.MemoryPerTask != nil && k.MemoryPerTask.N > 0 {
			ent.RAMBytes = calibrated(k.MemoryPerTask.Median*1024, src.Path, run)
		} else {
			ent.RAMBytes = missing("the driver sweep has no memory figure for this kind")
		}
		cc.Operations = append(cc.Operations, op)
		cc.Entities = append(cc.Entities, ent)
	}
	return nil
}

func addBaseline(cs *classes, src NamedBytes) error {
	var b baseline
	if err := json.Unmarshal(src.Data, &b); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(b.Host.CPU, b.Host.Cores, b.Host.MemoryGiB)
	tag := b.Inputs.Scenario + "-" + b.Inputs.Size
	run := tag + " build " + b.Host.Build
	fig := func(name string) (float64, bool) {
		for _, f := range b.Figures {
			if f.Name == name {
				return f.Median, true
			}
		}
		return 0, false
	}
	growth := missing("the baseline holds no database growth figure")
	if v, ok := fig("database_bytes_per_day_per_system"); ok {
		growth = calibrated(v, src.Path, run)
	}
	landing := capacity.OperationRow{Kind: "sample_landing/" + tag,
		Millicores: missing("the baseline reports server CPU for the whole fleet, not per sample"),
		Statements: missing("the baseline holds no statements per sample"),
		IOBytes:    missing("the baseline holds no I/O per sample"),
		DBMs:       notApplicable("not reported per sample"), WallMs: notApplicable("not reported per sample"),
		WALBytes: missing("the baseline holds no WAL per sample")}
	if v, ok := fig("wal_bytes_per_sample"); ok {
		landing.WALBytes = calibrated(v, src.Path, run)
	}
	cc.Operations = append(cc.Operations, landing)
	cc.Retention = append(cc.Retention, capacity.RetentionRow{Kind: "database_growth_per_system/" + tag, BytesPerDay: growth})
	for _, k := range []string{"metric_sample", "property_sample"} {
		if !hasRetention(cc, k) {
			cc.Retention = append(cc.Retention, capacity.RetentionRow{Kind: k,
				BytesPerDay: missing("no bench prices one " + strings.TrimSuffix(k, "_sample") + " sample's disk per day")})
		}
	}
	return nil
}

func hasRetention(c *capacity.ClassCosts, kind string) bool {
	for _, r := range c.Retention {
		if r.Kind == kind {
			return true
		}
	}
	return false
}
