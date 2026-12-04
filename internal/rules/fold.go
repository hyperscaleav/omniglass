package rules

import (
	"errors"
	"fmt"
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
// span.
const (
	FoldTimeInState FoldKind = "time_in_state"
)

// foldArg is what a fold takes between its parentheses.
type foldArg int

const (
	// argString is one quoted string literal.
	argString foldArg = iota + 1
)

// foldDef is one fold's grammar and where it applies: its argument, the
// lanes whose keys it reads, and why another lane's key cannot be folded by it.
type foldDef struct {
	arg   foldArg
	lanes []Lane
	why   string
}

// folds is the fold vocabulary. A fold is added here: its argument shape, its
// lanes, and (in storage) its query.
var folds = map[FoldKind]foldDef{
	FoldTimeInState: {arg: argString, lanes: []Lane{LaneProperty},
		why: "time_in_state reads a property's transitions; a metric is a number sampled over time, not a state held"},
}

// foldVocabulary says what a fold may be.
const foldVocabulary = `a fold is time_in_state("<value>")`

// Fold is one parsed fold: its kind and its argument.
type Fold struct {
	Kind FoldKind
	// Value is a string argument (time_in_state's value).
	Value string
}

// ParseFold reads a fold expression: a fold's name, then its argument in
// parentheses (time_in_state takes one double-quoted string literal). Every
// refusal says what a fold may be.
func ParseFold(src string) (Fold, error) {
	s := strings.TrimSpace(src)
	name, rest, _ := strings.Cut(s, "(")
	name = strings.TrimSpace(name)
	def, ok := folds[FoldKind(name)]
	if !ok {
		return Fold{}, fmt.Errorf("%q: %s", src, foldVocabulary)
	}
	f := Fold{Kind: FoldKind(name)}
	if !strings.Contains(s, "(") {
		return Fold{}, fmt.Errorf("%q: %s takes a value in parentheses: %s", src, name, foldVocabulary)
	}
	if !strings.HasSuffix(rest, ")") {
		return Fold{}, fmt.Errorf("%q: %s", src, foldVocabulary)
	}
	arg := strings.TrimSpace(strings.TrimSuffix(rest, ")"))
	switch def.arg {
	case argString:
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
	}
	return f, nil
}

// String is the fold's canonical expression: its name and its argument, a
// string re-quoted. ParseFold(f.String()) == f.
func (f Fold) String() string {
	return string(f.Kind) + "(" + strconv.Quote(f.Value) + ")"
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

// checkFoldOwner refuses a fold on a system rule's input: a system rule reads
// its members' current values, and a fold over a system's own key is #3171's.
// The one place that refusal is made.
func checkFoldOwner(ownerKind string) error {
	if ownerKind == OwnerSystem {
		return errors.New("a fold is a component rule's for now: a system rule's inputs read its members' current values (#3171)")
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
	if err := checkFoldOwner(ownerKind); err != nil {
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

// foldDoc says what a fold input's alias binds.
func foldDoc(x TypedInput) string {
	where := x.WindowExpr
	if window.IsDefault(where) {
		where = "the owner's default window (" + DefaultWindowVariable + ")"
	} else if x.Zone != "" {
		where += " in " + x.Zone
	}
	return fmt.Sprintf("%s: %s over %s, the share (0 to 1) of the window's span so far the key held the value, one number", x.Name(), x.Fold, where)
}
