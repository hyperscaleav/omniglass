package profile

import (
	"errors"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// MaxExpression is the longest expression a profile may hold, in characters.
// Longer logic is a Go block's, where it has tests.
const MaxExpression = 200

// scalarBuiltins are the functions an expression may call: each takes single
// values and gives one, so none walks a list.
var scalarBuiltins = []string{"abs", "ceil", "floor", "lower", "max", "min", "round", "trim", "upper"}

// formula is one compiled expression over the profile's state.
type formula struct {
	source string
	prog   *expression.Program
	state  state
	reads  []string
}

// formula compiles one expression that gives one value of the wanted type. It
// runs on Omniglass's own expression engine (internal/expression).
func (s state) formula(r *report, w word, want expression.Result) *formula {
	if n := utf8.RuneCountInString(w.s); n > MaxExpression {
		r.say(w.line, "an expression has at most %d characters, and this one has %d: use a Go block", MaxExpression, n)
		return nil
	}
	env, err := expression.EnvFor(s.env, want, expression.WithBuiltins(scalarBuiltins...), expression.WithSite("sim-profile"))
	if err != nil {
		r.say(w.line, "this state cannot be read by an expression: %v", err)
		return nil
	}
	root, _, err := expression.ParseTree(w.s, env)
	if err == nil {
		v := &reader{state: s}
		ast.Walk(&root, v)
		switch {
		case v.steps:
			r.say(w.line, "an expression gives one value: it holds no let and no ;")
			return nil
		case v.unknown != "":
			if s.has(r, word{v.unknown, w.line}) {
				r.say(w.line, "%s holds %s, which an expression cannot read", v.unknown, s.kinds[v.unknown])
			}
			return nil
		}
		var prog *expression.Program
		if prog, err = expression.Compile(w.s, env); err == nil {
			return &formula{source: w.s, prog: prog, state: s, reads: v.paths}
		}
	}
	r.say(w.line, "this expression does not work: %s", plainly(err))
	return nil
}

// plainWords are the engine's names for kinds of value, as a profile's author
// knows them.
var plainWords = map[string]string{"float64": "number", "int": "number", "string": "text", "bool": "true or false"}

var engineWords = strings.NewReplacer("unexpected token EOF", "it ends too soon", "[]interface {}", "a list", "this site admits", "you can use")

// goGroup is how the engine writes the type of a state group.
var goGroup = regexp.MustCompile(`struct \{.*\}`)

var goWord = regexp.MustCompile(`\b(float64|int|string|bool)\b`)

// plainly is an expression mistake without the engine's phase names.
func plainly(err error) string {
	var e *expression.Error
	if errors.As(err, &e) {
		return goWord.ReplaceAllStringFunc(goGroup.ReplaceAllString(engineWords.Replace(e.Message), "a group"), func(w string) string { return plainWords[w] })
	}
	return err.Error()
}

// reader finds the state paths an expression reads, the first it reads that is
// not there, and whether it holds more than one step.
type reader struct {
	state   state
	paths   []string
	unknown string
	steps   bool
}

func (v *reader) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.VariableDeclaratorNode, *ast.SequenceNode:
		v.steps = true
	case *ast.IdentifierNode, *ast.MemberNode:
		path := chain(n)
		if path == "" {
			return
		}
		if _, ok := v.state.index[path]; !ok {
			if v.unknown == "" || strings.HasPrefix(path, v.unknown+".") {
				v.unknown = path
			}
			return
		}
		if v.state.kinds[path] != kindGroup && !slices.Contains(v.paths, path) {
			v.paths = append(v.paths, path)
		}
	}
}

// chain is a dotted read as the path it names, "" for anything else.
func chain(n ast.Node) string {
	switch x := n.(type) {
	case *ast.IdentifierNode:
		return x.Value
	case *ast.MemberNode:
		key, ok := x.Property.(*ast.StringNode)
		if under := chain(x.Node); ok && under != "" {
			return under + "." + key.Value
		}
	}
	return ""
}

// run works the expression out for a component, reading only what it names. An
// expression that fails gives nil and says so in the log.
func (f *formula) run(d spec.Component) any {
	in := reflect.New(f.state.env).Elem()
	for _, path := range f.reads {
		at := in.FieldByIndex(f.state.index[path])
		switch at.Kind() {
		case reflect.String:
			at.SetString(spec.String(d, path))
		case reflect.Float64:
			at.SetFloat(spec.Float(d, path))
			if f.state.whole[path] {
				at.SetFloat(float64(spec.Int64(d, path)))
			}
		case reflect.Bool:
			at.SetBool(spec.Bool(d, path))
		}
	}
	out, err := f.prog.Run(in.Interface())
	if err != nil {
		slog.Warn("a simulation profile's expression failed", "component_id", d.ComponentID(), "expression", f.source, "error", err)
		return nil
	}
	return out
}

// holds is a condition: a missing one always holds, a failed one never does.
func (f *formula) holds(d spec.Component) bool { return f == nil || f.run(d) == true }

// said is a value worked out as text: a number written to a fixed count of
// decimals, or text as it is.
type said struct {
	f        *formula
	decimals *int
}

func (s said) text(d spec.Component) string {
	switch v := s.f.run(d).(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', *s.decimals, 64)
	case string:
		return v
	}
	return ""
}
