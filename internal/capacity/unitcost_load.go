package capacity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// NotApplicable marks a figure that does not exist for a row (a driver poll
// writes nothing itself; its samples are priced by the landing rows). It is a
// third CostState only in the unit-cost file: a figure that is not applicable
// is not missing.
const NotApplicable CostState = "not_applicable"

// UnitCostsGeneratedBy is the generated_by line of the committed file.
const UnitCostsGeneratedBy = "make gen (cmd/capacitygen)"

// Figure is one number of the unit-cost table with where it came from. A
// calibrated figure names its source file and run; a missing figure is 0 with
// a note saying what would fill it. Nothing in the table is a guess.
type Figure struct {
	Value  float64   `json:"value"`
	State  CostState `json:"state"`
	Source string    `json:"source,omitempty"`
	Run    string    `json:"run,omitempty"`
	Note   string    `json:"note,omitempty"`
}

// OperationRow is one priced operation: a rule kind's evaluation, a driver
// poll, a sample landing. DBMs and WallMs are the bench's database and wall
// time per evaluation, kept for the docs; they are not in UnitCosts.
type OperationRow struct {
	Kind        string `json:"kind"`
	WindowClass string `json:"window_class,omitempty"`
	Millicores  Figure `json:"millicores"`
	Statements  Figure `json:"statements"`
	WALBytes    Figure `json:"wal_bytes"`
	IOBytes     Figure `json:"io_bytes"`
	DBMs        Figure `json:"db_ms"`
	WallMs      Figure `json:"wall_ms"`
}

// EntityRow is the memory one held entity occupies.
type EntityRow struct {
	Entity   string `json:"entity"`
	RAMBytes Figure `json:"ram_bytes"`
}

// RetentionRow is the disk one retained unit of a kind occupies per day.
type RetentionRow struct {
	Kind        string `json:"kind"`
	BytesPerDay Figure `json:"bytes_per_day"`
}

// HostRecord is the machine a class of costs was measured on.
type HostRecord struct {
	Name     string `json:"name"`
	Cores    int    `json:"cores"`
	RAMBytes int64  `json:"ram_bytes"`
	Storage  string `json:"storage,omitempty"`
}

// WorkRow is the cost of one unit of one kind of work (#3391): a datapoint,
// a change, an event rule evaluation, a calc evaluation, a window evaluation
// or an event line, the server's CPU and the database's time each, from the
// bench's dial that turns that kind of work up.
type WorkRow struct {
	Kind       string `json:"kind"`
	Dial       string `json:"dial"`
	Millicores Figure `json:"millicores"`
	DBMs       Figure `json:"db_ms"`
}

// ClassCosts is the cost table for one host class.
type ClassCosts struct {
	Host       HostRecord     `json:"host"`
	Operations []OperationRow `json:"operations"`
	Entities   []EntityRow    `json:"entities"`
	Retention  []RetentionRow `json:"retention"`
	Work       []WorkRow      `json:"work"`
}

// UnitCostFile is docs/src/generated/unitcosts.json.
type UnitCostFile struct {
	GeneratedBy string       `json:"generated_by"`
	Classes     []ClassCosts `json:"classes"`
}

// JSON renders the file the way the generator writes it: indented, with a
// trailing newline.
func (f UnitCostFile) JSON() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseUnitCosts reads the generated file, refusing an unknown field and a
// figure that breaks the table's rules: a calibrated figure names its source
// and run, a missing or not-applicable figure is 0.
func ParseUnitCosts(b []byte) (UnitCostFile, error) {
	var f UnitCostFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return UnitCostFile{}, fmt.Errorf("parse unit costs: %w", err)
	}
	if len(f.Classes) == 0 {
		return UnitCostFile{}, errors.New("parse unit costs: no host class")
	}
	for _, c := range f.Classes {
		for _, o := range c.Operations {
			for name, fig := range map[string]Figure{"millicores": o.Millicores, "statements": o.Statements,
				"wal_bytes": o.WALBytes, "io_bytes": o.IOBytes, "db_ms": o.DBMs, "wall_ms": o.WallMs} {
				if err := fig.check(); err != nil {
					return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s %s: %w", c.Host.Name, o.Kind, name, err)
				}
			}
		}
		for _, e := range c.Entities {
			if err := e.RAMBytes.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s: %w", c.Host.Name, e.Entity, err)
			}
		}
		for _, r := range c.Retention {
			if err := r.BytesPerDay.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s: %w", c.Host.Name, r.Kind, err)
			}
		}
		for _, w := range c.Work {
			for name, fig := range map[string]Figure{"millicores": w.Millicores, "db_ms": w.DBMs} {
				if err := fig.check(); err != nil {
					return UnitCostFile{}, fmt.Errorf("parse unit costs: %s work %s %s: %w", c.Host.Name, w.Kind, name, err)
				}
			}
		}
	}
	return f, nil
}

func (f Figure) check() error {
	switch f.State {
	case Calibrated:
		if f.Source == "" || f.Run == "" {
			return errors.New("a calibrated figure names its source and run")
		}
	case Missing, NotApplicable:
		if f.Value != 0 {
			return fmt.Errorf("a %s figure is 0, not %v", f.State, f.Value)
		}
	default:
		return fmt.Errorf("unknown state %q", f.State)
	}
	return nil
}

// settled is whether a figure leaves a row usable: calibrated, or not a
// figure the row has.
func (f Figure) settled() bool { return f.State == Calibrated || f.State == NotApplicable }

// UnitCosts is the class's table in the model's types. A row is Calibrated
// only when every figure the row has is calibrated; otherwise it is Missing
// and its numbers are 0, never partial. The per-figure states stay on the
// file's rows for a reader that wants the figures that do exist.
func (c ClassCosts) UnitCosts() UnitCosts {
	host := HostClass{Name: c.Host.Name, Cores: c.Host.Cores, RAMBytes: c.Host.RAMBytes, Storage: c.Host.Storage}
	var out UnitCosts
	for _, o := range c.Operations {
		row := OperationCost{Kind: o.Kind, WindowClass: o.WindowClass, State: Missing, Host: host}
		if o.Millicores.settled() && o.Statements.settled() && o.WALBytes.settled() && o.IOBytes.settled() {
			row.State = Calibrated
			row.Millicores, row.Statements, row.WALBytes, row.IOBytes =
				o.Millicores.Value, o.Statements.Value, o.WALBytes.Value, o.IOBytes.Value
		}
		out.Operations = append(out.Operations, row)
	}
	for _, e := range c.Entities {
		row := EntityCost{Entity: e.Entity, State: Missing, Host: host}
		if e.RAMBytes.State == Calibrated {
			row.State, row.RAMBytes = Calibrated, e.RAMBytes.Value
		}
		out.Entities = append(out.Entities, row)
	}
	for _, r := range c.Retention {
		row := RetentionCost{Kind: r.Kind, State: Missing, Host: host}
		if r.BytesPerDay.State == Calibrated {
			row.State, row.BytesPerDay = Calibrated, r.BytesPerDay.Value
		}
		out.Retention = append(out.Retention, row)
	}
	return out
}

// WorkCosts is the class's cost per unit of work. A kind is Calibrated only
// when both its figures are; otherwise Missing, its numbers 0.
func (c ClassCosts) WorkCosts() []WorkCost {
	var out []WorkCost
	for _, w := range c.Work {
		row := WorkCost{Kind: w.Kind, State: Missing}
		if w.Millicores.State == Calibrated && w.DBMs.State == Calibrated {
			row.State, row.Millicores, row.DBMs = Calibrated, w.Millicores.Value, w.DBMs.Value
		}
		out = append(out, row)
	}
	return out
}
