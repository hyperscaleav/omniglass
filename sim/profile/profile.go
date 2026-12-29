// Package profile loads a simulation profile (ADR-4178): a simulated component
// written as YAML, which picks building blocks that are Go and fills them in.
//
// A profile holds what a component is (its state, its interfaces, what each
// route answers) and names the behavior it needs. The behavior is Go, in this
// package's blocks and the sim/behave primitives under them, where it has
// tests. Load turns the file into the same spec.Spec a Go family's Spec func
// returns, so nothing past the loader knows which it was.
//
// A profile stays small on purpose. It has no loops, includes or scripts, at
// most MaxLines lines, and an expression in it gives one value in at most
// MaxExpression characters. A file that breaks a rule, or has any other
// mistake, is refused whole, with the line and the reason of each mistake.
//
// The shipped profiles are in internal/labcatalog/profiles, never under sim/.
package profile

import (
	"io/fs"
	"path"
	"reflect"
	"strings"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// MaxLines is the longest a profile may be. One that needs more is hiding
// behavior that belongs in a block.
const MaxLines = 450

// Load reads one profile. The error is a Problems: every mistake in the file,
// each with its line.
func Load(name string, data []byte) (spec.Spec, error) {
	r := &report{file: name}
	root := parse(r, data)
	if root == nil {
		return spec.Spec{}, r.err()
	}
	var f file
	fill(r, root, reflect.ValueOf(&f).Elem(), "a profile")
	if err := r.err(); err != nil {
		return spec.Spec{}, err
	}
	s := build(r, f)
	if err := r.err(); err != nil {
		return spec.Spec{}, err
	}
	return s, nil
}

// LoadDir reads every profile in a directory, one to a file named for it, in
// name order.
func LoadDir(files fs.FS) ([]spec.Spec, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var out []spec.Spec
	var wrong Problems
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".yaml" {
			wrong = append(wrong, Problem{e.Name(), 1, "this directory holds profiles only, each one .yaml file"})
			continue
		}
		data, err := fs.ReadFile(files, e.Name())
		if err != nil {
			return nil, err
		}
		s, err := Load(e.Name(), data)
		if ps, ok := err.(Problems); ok {
			wrong = append(wrong, ps...)
			continue
		} else if err != nil {
			return nil, err
		}
		if stem := strings.TrimSuffix(e.Name(), ".yaml"); s.Name != stem {
			wrong = append(wrong, Problem{e.Name(), 1, "a file is named for its profile: this one holds " + s.Name})
			continue
		}
		out = append(out, s)
	}
	if len(wrong) > 0 {
		return nil, wrong
	}
	return out, nil
}
