package expression

import (
	"fmt"
	"slices"
	"testing"

	"github.com/expr-lang/expr/ast"
)

type partialEnv struct {
	A  bool      `expr:"a"`
	B  bool      `expr:"b"`
	S  string    `expr:"s"`
	T  string    `expr:"t"`
	N  int       `expr:"n"`
	L  []float64 `expr:"l"`
	Ls []float64 `expr:"ls"`
}

// readNames names each thing a node reads by the name it has in the expression.
func readNames(ast.Node) func(ast.Node) []string {
	return func(n ast.Node) []string {
		var out []string
		for name := range names(n) {
			out = append(out, name)
		}
		return out
	}
}

// Everything a read could say, for a read that is not there: a test may come out
// one way only when it does whatever the read says.
func TestAPartialResultHoldsWhateverTheUnknownSays(t *testing.T) {
	env := MustEnv[partialEnv](Bool, WithBuiltins(CriteriaBuiltins()...))
	for _, c := range []struct {
		src     string
		in      partialEnv
		unknown []string
		want    string
	}{
		{`a || s == "bad"`, partialEnv{A: true}, []string{"s"}, "true"},
		{`a || s == "bad"`, partialEnv{}, []string{"s"}, "unknown"},
		{`s == "bad" || a`, partialEnv{A: true}, []string{"s"}, "true"},
		{`a && s == "bad"`, partialEnv{A: true}, []string{"s"}, "unknown"},
		{`a && s == "bad"`, partialEnv{}, []string{"s"}, "false"},
		{`s == "bad" && a`, partialEnv{}, []string{"s"}, "false"},
		{`s != "good"`, partialEnv{}, []string{"s"}, "unknown"},
		{`not (s == "good")`, partialEnv{}, []string{"s"}, "unknown"},
		{`!(s == "good" && a)`, partialEnv{}, []string{"s"}, "true"},
		{`s == ""`, partialEnv{}, []string{"s"}, "unknown"},
		{`n < 5`, partialEnv{}, []string{"n"}, "unknown"},
		{`s == s`, partialEnv{}, []string{"s"}, "unknown"},
		{`a ? s == "bad" : b`, partialEnv{B: true}, []string{"s"}, "true"},
		{`s == "bad" ? a : b`, partialEnv{A: true, B: true}, []string{"s"}, "unknown"},
		{`let x = s; x == "bad" || a`, partialEnv{A: true}, []string{"s"}, "true"},
		{`let x = s; x == "bad" || a`, partialEnv{}, []string{"s"}, "unknown"},
		{`let x = s; let y = x + t; let z = n > 1; y == "bad" || z`, partialEnv{N: 2}, []string{"s"}, "true"},
		{`let x = s; let y = x + t; let z = n > 1; y == "bad" || z`, partialEnv{}, []string{"s"}, "unknown"},
		// The second side is only safe to run once the first is known.
		{`len(ls) > 0 && l[0] > 1`, partialEnv{}, []string{"ls"}, "unknown"},
		// Nothing unknown is read, so it is the expression as it is.
		{`a || s == "bad"`, partialEnv{S: "bad"}, nil, "true"},
		{`let x = s; x == "bad" && !a`, partialEnv{S: "bad"}, []string{"t"}, "true"},
	} {
		p, err := NewPartial(c.src, env, readNames)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		out, known, err := p.Run(c.in, func(r string) bool { return slices.Contains(c.unknown, r) }, nil)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		got := "unknown"
		if known {
			got = fmt.Sprint(out)
		}
		if got != c.want {
			t.Errorf("%s with %v unknown is %s, want %s", c.src, c.unknown, got, c.want)
		}
	}
}

// With nothing unknown a split expression says what the whole one does.
func TestAPartialWithNothingUnknownIsTheExpression(t *testing.T) {
	env := MustEnv[partialEnv](Float, WithBuiltins(CriteriaBuiltins()...), WithListFunctions(ListFunctions()...))
	for _, src := range []string{
		`any(l, # > 3) ? 1.0 : 0.0`,
		`a && b ? max(l) : b ? 2.0 : 0.5`,
		`let m = max(l); a || m > 3 ? m : 0.0`,
	} {
		whole, err := Compile(src, env)
		if err != nil {
			t.Fatal(err)
		}
		split, err := NewPartial(src, env, readNames)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 8 {
			in := partialEnv{A: i&1 > 0, B: i&2 > 0, L: []float64{1, float64(i)}}
			want, err := whole.Run(in)
			if err != nil {
				t.Fatal(err)
			}
			got, known, err := split.Run(in, func(string) bool { return false }, nil)
			if err != nil || !known || got != want {
				t.Errorf("%s on %+v: %v (known %v, %v), want %v", src, in, got, known, err, want)
			}
		}
	}
}

// What a part that fails to run means is the caller's to say, and it is asked only
// when one does.
func TestAPartThatFailsMeansWhatTheCallerSays(t *testing.T) {
	env := MustEnv[partialEnv](Bool, WithBuiltins(CriteriaBuiltins()...))
	in := partialEnv{L: []float64{1}}
	for _, c := range []struct {
		src          string
		onFail       OnFail
		known, fails bool
		asked        bool
	}{
		{"l[1] > 0", Fails, false, true, true},
		{"l[1] > 0", Unknown, false, false, true},
		{"l[1] > 0", Waits, false, true, true},
		// a is unknown, and may be what keeps l[1] from being run.
		{"a && l[1] > 0", Fails, false, false, true},
		{"a && l[1] > 0", Unknown, false, false, true},
		{"a && l[1] > 0", Waits, false, true, true},
		{"l[0] > 0", Waits, true, false, false},
	} {
		p, err := NewPartial(c.src, env, readNames)
		if err != nil {
			t.Fatal(err)
		}
		asked := false
		_, known, err := p.Run(in, func(r string) bool { return r == "a" }, func() OnFail { asked = true; return c.onFail })
		if known != c.known || (err != nil) != c.fails || asked != c.asked {
			t.Errorf("%s, %v: known %v, %v, asked %v", c.src, c.onFail, known, err, asked)
		}
	}
}
