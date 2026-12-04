package rules

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/window"
)

// A fold (#3103) reads an input's key over a standard window (internal/window)
// and folds it into one number on the server, so a rule computes a share like
// availability over a month without loading a month of samples into the
// expression. The input binds its alias as that number, never a list.

// FoldKind names a fold.
type FoldKind string

// The folds. time_in_state is the share of the read span (0 to 1) a property
// held a value, exact over its transitions and the value carried into the
// span. The metric folds (#3170) fold a metric's samples in the span: avg,
// sum, count, min, max, first, last and rate combine across hours, so they
// read the hourly trends for whole hours; the percentiles and time_above do
// not, so they read the samples alone.
const (
	FoldTimeInState FoldKind = "time_in_state"
	FoldAvg         FoldKind = "avg"
	FoldSum         FoldKind = "sum"
	FoldCount       FoldKind = "count"
	FoldMin         FoldKind = "min"
	FoldMax         FoldKind = "max"
	FoldFirst       FoldKind = "first"
	FoldLast        FoldKind = "last"
	FoldRate        FoldKind = "rate"
	FoldP50         FoldKind = "p50"
	FoldP95         FoldKind = "p95"
	FoldP99         FoldKind = "p99"
	FoldTimeAbove   FoldKind = "time_above"
)

// FoldRead is the tier of history a fold reads, which bounds how far back its
// window may reach.
type FoldRead int

const (
	// FoldReadsTransitions reads a property's transitions.
	FoldReadsTransitions FoldRead = iota + 1
	// FoldReadsTrends reads a metric's hourly trends for the span's whole
	// compacted hours and its samples for the rest: the fold combines
	// across hours.
	FoldReadsTrends
	// FoldReadsRaw reads a metric's samples alone: the fold does not combine
	// across hours (#3166 adds the per-hour partials that would).
	FoldReadsRaw
)

// foldArg is what a fold takes between its parentheses.
type foldArg int

const (
	// argNone is nothing: the fold is its bare name (empty parentheses
	// accepted).
	argNone foldArg = iota
	// argString is one quoted string literal.
	argString
	// argNumber is one finite number.
	argNumber
)

// foldDef is one fold's grammar and where it applies: its argument, the
// lanes whose keys it reads, why another lane's key cannot be folded by it,
// the tier it reads, what its number is (binds, for the binding's doc), and
// a percentile's fraction.
type foldDef struct {
	arg   foldArg
	lanes []Lane
	why   string
	reads FoldRead
	binds func(Fold) string
	pct   float64
}

const metricWhy = "a property holds states, folded with time_in_state(\"<value>\")"

// metricFold is a metric fold's entry: it reads the tier reads and binds what
// binds says.
func metricFold(reads FoldRead, binds string) foldDef {
	return foldDef{lanes: []Lane{LaneMetric}, why: metricWhy, reads: reads, binds: func(Fold) string { return binds }}
}

// percentileFold is a percentile's entry.
func percentileFold(pct float64) foldDef {
	d := metricFold(FoldReadsRaw, fmt.Sprintf("the %gth percentile of the key's samples in the window's span so far", pct*100))
	d.pct = pct
	return d
}

// folds is the fold vocabulary. A fold is added here: its argument shape, its
// lanes, its tier, and (in storage) its query.
var folds = map[FoldKind]foldDef{
	FoldTimeInState: {arg: argString, lanes: []Lane{LaneProperty}, reads: FoldReadsTransitions,
		why: "time_in_state reads a property's transitions; a metric is a number sampled over time, not a state held",
		binds: func(Fold) string {
			return "the share (0 to 1) of the window's span so far the key held the value"
		}},
	FoldAvg:   metricFold(FoldReadsTrends, "the mean of the key's samples in the window's span so far"),
	FoldSum:   metricFold(FoldReadsTrends, "the sum of the key's samples in the window's span so far"),
	FoldCount: metricFold(FoldReadsTrends, "how many samples the key has in the window's span so far"),
	FoldMin:   metricFold(FoldReadsTrends, "the least of the key's samples in the window's span so far"),
	FoldMax:   metricFold(FoldReadsTrends, "the greatest of the key's samples in the window's span so far"),
	FoldFirst: metricFold(FoldReadsTrends, "the key's first sample in the window's span"),
	FoldLast:  metricFold(FoldReadsTrends, "the key's last sample in the window's span so far"),
	FoldRate: metricFold(FoldReadsTrends,
		"the key's change per second over the window's span so far: its last sample less its first, over the seconds between them"),
	FoldP50: percentileFold(0.50),
	FoldP95: percentileFold(0.95),
	FoldP99: percentileFold(0.99),
	FoldTimeAbove: {arg: argNumber, lanes: []Lane{LaneMetric}, why: metricWhy, reads: FoldReadsRaw,
		binds: func(f Fold) string {
			return "the seconds of the window's span so far the key was above " + formatThreshold(f.Threshold) +
				", each sample holding until the next"
		}},
}

// foldVocabulary says what a fold may be.
const foldVocabulary = `a fold is time_in_state("<value>") on a property, or on a metric avg, sum, count, min, max, first, last, rate, p50, p95, p99 or time_above(<number>)`

// Fold is one parsed fold: its kind and its argument.
type Fold struct {
	Kind FoldKind
	// Value is a string argument (time_in_state's value).
	Value string
	// Threshold is a number argument (time_above's threshold).
	Threshold float64
}

// Reads is the tier of history the fold reads.
func (f Fold) Reads() FoldRead { return folds[f.Kind].reads }

// Percentile is a percentile fold's fraction (0.95 for p95); 0 for any other.
func (f Fold) Percentile() float64 { return folds[f.Kind].pct }

// formatThreshold is a threshold's canonical spelling: the shortest that
// reads back as the same number.
func formatThreshold(x float64) string { return strconv.FormatFloat(x, 'g', -1, 64) }

// ParseFold reads a fold expression: a fold's name, then its argument in
// parentheses (time_in_state takes one double-quoted string literal,
// time_above one number, the rest nothing, their parentheses optional).
// Every refusal says what a fold may be.
func ParseFold(src string) (Fold, error) {
	s := strings.TrimSpace(src)
	name, rest, paren := strings.Cut(s, "(")
	name = strings.TrimSpace(name)
	def, ok := folds[FoldKind(name)]
	if !ok {
		return Fold{}, fmt.Errorf("%q: %s", src, foldVocabulary)
	}
	f := Fold{Kind: FoldKind(name)}
	if paren && !strings.HasSuffix(rest, ")") {
		return Fold{}, fmt.Errorf("%q: %s", src, foldVocabulary)
	}
	arg := strings.TrimSpace(strings.TrimSuffix(rest, ")"))
	switch def.arg {
	case argNone:
		if arg != "" {
			return Fold{}, fmt.Errorf("%q: %s takes nothing in parentheses: %s", src, name, foldVocabulary)
		}
	case argString:
		if !paren {
			return Fold{}, fmt.Errorf("%q: %s takes a value in parentheses: %s", src, name, foldVocabulary)
		}
		if arg == "" {
			return Fold{}, fmt.Errorf("%q: %s takes a value to count, e.g. %s(\"healthy\")", src, name, name)
		}
		v, err := strconv.Unquote(arg)
		if err != nil || !strings.HasPrefix(arg, `"`) {
			return Fold{}, fmt.Errorf("%q: %s takes one double-quoted value, e.g. %s(\"healthy\")", src, name, name)
		}
		if v == "" {
			return Fold{}, fmt.Errorf("%q: %s takes a value to count, not the empty string", src, name)
		}
		f.Value = v
	case argNumber:
		if arg == "" {
			return Fold{}, fmt.Errorf("%q: %s takes a threshold in parentheses, e.g. %s(80)", src, name, name)
		}
		x, err := strconv.ParseFloat(arg, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return Fold{}, fmt.Errorf("%q: %s takes a number, one finite one, e.g. %s(80)", src, name, name)
		}
		f.Threshold = x
	}
	return f, nil
}

// String is the fold's canonical expression: its name, and its argument in
// parentheses, a string re-quoted, a number in its shortest form.
// ParseFold(f.String()) == f.
func (f Fold) String() string {
	switch folds[f.Kind].arg {
	case argString:
		return string(f.Kind) + "(" + strconv.Quote(f.Value) + ")"
	case argNumber:
		return string(f.Kind) + "(" + formatThreshold(f.Threshold) + ")"
	}
	return string(f.Kind)
}

// checkLane refuses a fold on a key of a lane it does not read, naming why.
func (f Fold) checkLane(lane Lane) error {
	def := folds[f.Kind]
	if slices.Contains(def.lanes, lane) {
		return nil
	}
	return fmt.Errorf("%s folds a %s key, not a %s key: %s", f.Kind, def.lanes[0], lane, def.why)
}

// FoldInput parses a fold input's window (in its zone) and its fold.
func FoldInput(x TypedInput) (window.Window, Fold, error) {
	w, err := window.Parse(x.WindowExpr, x.Zone)
	if err != nil {
		return window.Window{}, Fold{}, err
	}
	f, err := ParseFold(x.Fold)
	return w, f, err
}

// checkFoldOwner refuses a fold the rule's owner may not make. A fold reads
// the owner's own series of its key (#3171): a component's, or a system's
// own (never its members'; a system rule's plain inputs read those). health
// is foldable on a system rule alone (ADR-3171): a system rule's output
// cannot raise an alarm (#1002), so nothing it writes can move health again,
// while a component rule's output can be judged by an event rule into an
// alarm that moves the very health it folds. The one place that refusal is
// made.
func checkFoldOwner(ownerKind string, x TypedInput) error {
	if x.Key == HealthKey && ownerKind != OwnerSystem {
		return fmt.Errorf("%s is folded by a system rule only: a component rule's output can raise an alarm, which moves the component's %s, so the rule would feed back into its own input (ADR-3171)", HealthKey, HealthKey)
	}
	return nil
}

// checkFold checks a fold input, each refusal on its field: the window and
// the fold go together, a fold is not also a window_seconds read, the window
// parses or is the default (which takes no zone beside it: its value names
// one), the zone is an IANA zone, the fold
// parses and folds the key's lane, and the rule's owner may fold.
func checkFold(ownerKind string, i int, x TypedInput) error {
	field := func(f string) string { return fmt.Sprintf("inputs[%d].%s", i, f) }
	switch {
	case x.WindowExpr == "" && x.Fold == "" && x.Zone == "":
		return nil
	case x.WindowExpr == "" && x.Fold == "":
		return calcErr(field("zone"), "a zone places a window; give the input a window and a fold, or no zone")
	case x.WindowExpr == "":
		return calcErr(field("window"), "a fold and a window go together: the fold reads its key over the window (e.g. month, last_7d)")
	case x.Fold == "":
		return calcErr(field("fold"), `a window and a fold go together: the window is what the fold reads its key over (e.g. time_in_state("healthy"))`)
	case x.Window > 0:
		return calcErr(field("window_seconds"), "an input reads either window_seconds (its samples as a list) or a window with a fold (one number), not both")
	}
	if window.IsDefault(x.WindowExpr) {
		// The owner's default window (#3172), resolved at compute time
		// through the variable cascade; its value names its zone.
		if x.Zone != "" {
			return calcErr(field("zone"), "the default window carries its own zone (the "+DefaultWindowVariable+" variable's); give no zone beside default")
		}
	} else {
		if _, err := window.Parse(x.WindowExpr, ""); err != nil {
			return &CalcError{Field: field("window"), Err: err}
		}
		if _, err := window.Parse(x.WindowExpr, x.Zone); err != nil {
			return &CalcError{Field: field("zone"), Err: err}
		}
	}
	f, err := ParseFold(x.Fold)
	if err != nil {
		return &CalcError{Field: field("fold"), Err: err}
	}
	if err := checkFoldOwner(ownerKind, x); err != nil {
		return &CalcError{Field: field("fold"), Err: err}
	}
	if err := f.checkLane(x.Lane); err != nil {
		return &CalcError{Field: field("fold"), Err: err}
	}
	return nil
}

// CanonicalFoldInput rewrites a fold input's window, zone and fold to their
// canonical forms (window.Window.String, its zone, Fold.String), so a rule
// stores and compares one spelling however it was written: a rolling window
// keeps no zone, a calendar window's absent zone is UTC, and the default
// window is the word default (its zone is its value's). An input that does
// not parse is returned as it is, for the check to refuse.
func CanonicalFoldInput(in CalcInput) CalcInput {
	if in.WindowExpr == "" || in.Fold == "" {
		return in
	}
	if window.IsDefault(in.WindowExpr) {
		if f, err := ParseFold(in.Fold); err == nil {
			in.WindowExpr, in.Fold = window.Default, f.String()
		}
		return in
	}
	w, err := window.Parse(in.WindowExpr, in.Zone)
	if err != nil {
		return in
	}
	f, err := ParseFold(in.Fold)
	if err != nil {
		return in
	}
	in.WindowExpr, in.Zone, in.Fold = w.String(), w.Zone(), f.String()
	return in
}

// foldDoc says what a fold input's alias binds on an owner kind: a
// component's series of the key, or the system's own.
func foldDoc(ownerKind string, x TypedInput) string {
	where := x.WindowExpr
	if window.IsDefault(where) {
		where = "the owner's default window (" + DefaultWindowVariable + ")"
	} else if x.Zone != "" {
		where += " in " + x.Zone
	}
	whose := "the component's"
	if ownerKind == OwnerSystem {
		whose = "the system's own"
	}
	f, err := ParseFold(x.Fold)
	if err != nil {
		return fmt.Sprintf("%s: %s over %s of %s series, one number", x.Name(), x.Fold, where, whose)
	}
	return fmt.Sprintf("%s: %s over %s of %s series, %s, one number", x.Name(), f, where, whose, folds[f.Kind].binds(f))
}
