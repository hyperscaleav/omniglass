package evalbench

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The window classes a rule's evaluation is costed under (#3353): how much
// of a series' past the evaluation reads back decides what it costs.
const (
	// WindowNone reads only the newest sample of each input.
	WindowNone = "none"
	// WindowShort reads a rolling window shorter than LongWindowCut.
	WindowShort = "short"
	// WindowLong reads a rolling window of LongWindowCut or more, or a
	// calendar span (a fold over a span of time).
	WindowLong = "long"
	// WindowUnclassified is an evaluation whose rule the report could not
	// name (the evaluator booked it to no rule id).
	WindowUnclassified = "unclassified"
)

// LongWindowCut is the one place the short and long classes divide: a rolling
// window of this length or more, or any calendar span, is long.
const LongWindowCut = time.Hour

// windowClasses are the classes in report order; a class's index is its
// bucket in a ledger.
var windowClasses = []string{WindowNone, WindowShort, WindowLong, WindowUnclassified}

const nClasses = 4

func classIndex(class string) int {
	for i, c := range windowClasses {
		if c == class {
			return i
		}
	}
	return nClasses - 1
}

// ClassifyWindow is the class of a rule whose widest rolling input window is
// rolling and which reads a calendar span when span is set.
func ClassifyWindow(rolling time.Duration, span bool) string {
	switch {
	case span || rolling >= LongWindowCut:
		return WindowLong
	case rolling > 0:
		return WindowShort
	default:
		return WindowNone
	}
}

// readRuleClasses is every rule's window class by rule id: a calc rule by
// its inputs' windows, an event rule by its sample window.
func readRuleClasses(ctx context.Context, conn *pgx.Conn) (map[string]string, error) {
	out := map[string]string{}
	for _, tier := range []string{"component", "system"} {
		rows, err := conn.Query(ctx, fmt.Sprintf(`select r.id::text, coalesce(max(i.window_seconds), 0), coalesce(bool_or(i."window" is not null), false)
			from %[1]s_calc_rule r left join %[1]s_calc_rule_input i on i.rule_id = r.id group by r.id`, tier))
		if err != nil {
			return nil, fmt.Errorf("evalbench: read the %s calc rules' windows: %w", tier, err)
		}
		for rows.Next() {
			var id string
			var secs int
			var span bool
			if err := rows.Scan(&id, &secs, &span); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = ClassifyWindow(time.Duration(secs)*time.Second, span)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		var has bool
		if err := conn.QueryRow(ctx, `select exists (select 1 from information_schema.columns where table_name = $1 and column_name = 'sample_window')`,
			tier+"_event_rule").Scan(&has); err != nil {
			return nil, err
		}
		if !has {
			rows, err = conn.Query(ctx, fmt.Sprintf(`select id::text from %s_event_rule`, tier))
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return nil, err
				}
				out[id] = WindowNone
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			continue
		}
		rows, err = conn.Query(ctx, fmt.Sprintf(`select id::text, extract(epoch from sample_window)::float8 from %s_event_rule`, tier))
		if err != nil {
			return nil, fmt.Errorf("evalbench: read the %s event rules' windows: %w", tier, err)
		}
		for rows.Next() {
			var id string
			var secs float64
			if err := rows.Scan(&id, &secs); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = ClassifyWindow(time.Duration(secs*float64(time.Second)), false)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// classTotals are the evaluations of one rule kind in one window class and
// the wall time they were given.
type classTotals struct{ evaluations, nanos int64 }

// WindowCost is one rule kind's evaluations in one window class: totals and
// the cost of one evaluation. The wall time is the evaluations' own (a unit's
// time shared among its rules by evaluations); the statements, database time,
// WAL, CPU and I/O are the kind's, split over its classes by their share of the
// kind's wall time, since a statement carries its rule kind but not its rule.
type WindowCost struct {
	Kind        storage.EvalKind `json:"kind"`
	WindowClass string           `json:"window_class"`
	Evaluations int64            `json:"evaluations"`
	Statements  float64          `json:"statements"`
	DBMs        float64          `json:"db_ms"`
	WallMs      float64          `json:"wall_ms"`
	WALBytes    float64          `json:"wal_bytes"`
	CPUMs       float64          `json:"cpu_ms"`
	PGCPUMs     *float64         `json:"pg_cpu_ms,omitempty"`
	IOBytes     *float64         `json:"io_bytes,omitempty"`

	WallMsPerEval float64  `json:"wall_ms_per_evaluation"`
	DBMsPerEval   float64  `json:"db_ms_per_evaluation"`
	StmtsPerEval  float64  `json:"statements_per_evaluation"`
	WALPerEval    float64  `json:"wal_bytes_per_evaluation"`
	CPUPerEval    float64  `json:"cpu_ms_per_evaluation"`
	PGCPUPerEval  *float64 `json:"pg_cpu_ms_per_evaluation,omitempty"`
	IOPerEval     *float64 `json:"io_bytes_per_evaluation,omitempty"`
}

// windowCosts splits each kind's evaluation and claim-overhead costs over the
// kind's window classes. A class with no evaluations has no row.
func windowCosts(kcs []KindCost, tot [nKinds][nClasses]classTotals) []WindowCost {
	var out []WindowCost
	for k, kind := range storage.EvalKinds() {
		var all KindCost
		var stmts float64
		for _, kc := range kcs {
			if kc.Kind != kind || (kc.Role != RoleEvaluation && kc.Role != RoleClaimOverhead) {
				continue
			}
			stmts += float64(kc.Statements)
			all.DBMs += kc.DBMs
			all.WALBytes += kc.WALBytes
			all.CPUMs += kc.CPUMs
			all.PGCPUMs = addPtr(all.PGCPUMs, kc.PGCPUMs)
			all.IOBytes = addPtr(all.IOBytes, kc.IOBytes)
		}
		var nanos, evals int64
		for c := range nClasses {
			nanos += tot[k+1][c].nanos
			evals += tot[k+1][c].evaluations
		}
		for c, class := range windowClasses {
			t := tot[k+1][c]
			if t.evaluations == 0 {
				continue
			}
			share := 0.0
			switch {
			case nanos > 0:
				share = float64(t.nanos) / float64(nanos)
			case evals > 0:
				share = float64(t.evaluations) / float64(evals)
			}
			w := WindowCost{Kind: kind, WindowClass: class, Evaluations: t.evaluations,
				Statements: round2(stmts * share), DBMs: round2(all.DBMs * share), WallMs: millis(time.Duration(t.nanos)),
				WALBytes: round2(all.WALBytes * share), CPUMs: round4(all.CPUMs * share),
				PGCPUMs: scalePtr4(all.PGCPUMs, share), IOBytes: scalePtr(all.IOBytes, share)}
			w.WallMsPerEval = per(w.WallMs, w.Evaluations)
			w.DBMsPerEval = per(w.DBMs, w.Evaluations)
			w.StmtsPerEval = per(w.Statements, w.Evaluations)
			w.WALPerEval = per(w.WALBytes, w.Evaluations)
			w.CPUPerEval = per4(w.CPUMs, w.Evaluations)
			w.PGCPUPerEval = perPtr4(w.PGCPUMs, w.Evaluations)
			w.IOPerEval = perPtr(w.IOBytes, w.Evaluations)
			out = append(out, w)
		}
	}
	return out
}

func addPtr(a, b *float64) *float64 {
	switch {
	case b == nil:
		return a
	case a == nil:
		v := *b
		return &v
	}
	v := *a + *b
	return &v
}

func scalePtr(a *float64, f float64) *float64 {
	if a == nil {
		return nil
	}
	v := round2(*a * f)
	return &v
}

func perPtr(a *float64, n int64) *float64 {
	if a == nil {
		return nil
	}
	v := per(*a, n)
	return &v
}

func scalePtr4(a *float64, f float64) *float64 {
	if a == nil {
		return nil
	}
	v := round4(*a * f)
	return &v
}

func perPtr4(a *float64, n int64) *float64 {
	if a == nil {
		return nil
	}
	v := per4(*a, n)
	return &v
}
