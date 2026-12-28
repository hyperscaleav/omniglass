package profile

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// A block is behavior written in Go that a profile picks by name and fills in.
// The behavior itself is a sim/behave primitive; a block joins it to the state
// paths and numbers a profile gives. Each lives in block_<name>.go with its
// tests in block_<name>_test.go, and a build test fails one that has none.
type block struct {
	// takes are the settings a profile gives the block under with.
	takes []setting
	// check, when set, refuses settings that are each fine and wrong together.
	check func(settings) string
	make  func(settings) part
}

// setting is one thing a block is told. An optional one is false, zero or empty
// when it is not given.
type setting struct {
	name     string
	is       settingKind
	optional bool
}

type settingKind int

const (
	aNumber settingKind = iota
	aFlag
	aText
	// aName is text that names something in the block's own notes.
	aName
	// The rest are state paths, by what the path holds.
	pathOfNumber
	pathOfCount // a number that is always whole
	pathOfFlag
	pathOfText
)

// settings are a block's checked settings.
type settings map[string]any

func (s settings) text(name string) string { v, _ := s[name].(string); return v }
func (s settings) flag(name string) bool   { v, _ := s[name].(bool); return v }
func (s settings) number(name string) float64 {
	if i, ok := s[name].(int); ok {
		return float64(i)
	}
	v, _ := s[name].(float64)
	return v
}

// part is a block as one profile uses it.
type part struct {
	// writes are the paths the block changes, its own notes among them, in the
	// order the console lists them.
	writes []string
	// keeps are the block's own notes by name, each with what it starts at. A
	// profile neither lists nor reads them.
	keeps map[string]any
	run   func(spec.Component, spec.TickContext) []surface.Change
	// happens are the names of what one turn may do, and happened is the one it
	// did, "" for nothing: what a change's events are sent on.
	happens  []string
	happened func(spec.Component) string
	// offers are values an event may read as block.<name>.
	offers map[string]func(spec.Component) any
	// actions are what a route may ask of the block.
	actions map[string]func(spec.Component) []surface.Change
}

// note is where a block keeps one of its own notes.
func note(name string) string { return blockRoot + "." + name }

// notes are where a block keeps several.
func notes(names ...string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = note(name)
	}
	return out
}

// sets are the profile's own paths the block changes.
func (p part) sets() []string {
	return slices.DeleteFunc(slices.Clone(p.writes), func(path string) bool { return strings.HasPrefix(path, blockRoot+".") })
}

// blocks is every block a profile may use.
var blocks = map[string]block{
	"call":           callBlock,
	"drift":          driftBlock,
	"meeting-signal": meetingSignalBlock,
	"people-count":   peopleCountBlock,
	"trip":           tripBlock,
}

// use checks a step's settings against its block and builds the part, false
// when it is wrong.
func use(r *report, st state, s step) (part, bool) {
	b, ok := blocks[s.Use.s]
	if !ok {
		r.say(s.Use.line, "there is no block named %q: the blocks are %s", s.Use.s, list(slices.Sorted(maps.Keys(blocks))))
		return part{}, false
	}
	got, ok := b.settings(r, st, s)
	if !ok {
		return part{}, false
	}
	if b.check != nil {
		if why := b.check(got); why != "" {
			r.say(s.At.on("with"), "%s", why)
			return part{}, false
		}
	}
	return b.make(got), true
}

func (b block) settings(r *report, st state, s step) (settings, bool) {
	before := len(r.found)
	out, given := settings{}, map[string]*yaml.Node{}
	names := make([]string, len(b.takes))
	for i, t := range b.takes {
		names[i] = t.name
	}
	if s.With != nil {
		if s.With.Kind != yaml.MappingNode {
			r.say(s.With.Line, "%q should be a group of settings", "with")
			return nil, false
		}
		for i := 0; i+1 < len(s.With.Content); i += 2 {
			k := s.With.Content[i]
			if !slices.Contains(names, k.Value) {
				r.say(k.Line, "the %s block has no setting %q: it takes %s", s.Use.s, k.Value, list(names))
				continue
			}
			given[k.Value] = s.With.Content[i+1]
		}
	}
	for _, t := range b.takes {
		n, ok := given[t.name]
		if !ok {
			if !t.optional {
				r.say(s.At.on("with"), "the %s block needs %q", s.Use.s, t.name)
			}
			continue
		}
		t.read(r, st, n, out)
	}
	return out, len(r.found) == before
}

// read checks one setting and keeps it.
func (t setting) read(r *report, st state, n *yaml.Node, out settings) {
	switch t.is {
	case aNumber:
		switch v := scalar(r, n).(type) {
		case int, float64:
			out[t.name] = v
		default:
			r.say(n.Line, "%q should be a number", t.name)
		}
	case aFlag:
		if v, ok := scalar(r, n).(bool); ok {
			out[t.name] = v
			return
		}
		r.say(n.Line, "%q should be true or false", t.name)
	case aText, aName:
		s, ok := textOf(r, n, t.name)
		if ok && t.is == aName && !identifier.MatchString(s) {
			r.say(n.Line, "%q should be one word of letters, digits and _, not %q", t.name, s)
			return
		}
		out[t.name] = s
	default:
		want := map[settingKind]kind{pathOfNumber: kindNumber, pathOfCount: kindNumber, pathOfFlag: kindFlag, pathOfText: kindText}[t.is]
		if s, ok := textOf(r, n, t.name); ok && st.has(r, word{s, n.Line}, want) {
			out[t.name] = s
			if t.is == pathOfCount {
				st.whole[s] = true
			}
		}
	}
}

// changes pairs paths with values in order, the way a block writes its state.
func changes(pairs ...any) []surface.Change {
	out := make([]surface.Change, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, surface.Change{Path: fmt.Sprint(pairs[i]), Value: pairs[i+1]})
	}
	return out
}
