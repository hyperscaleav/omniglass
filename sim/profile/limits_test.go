package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A profile stays small and plain (ADR-4178). Each limit is held here.

func TestAProfileHasAtMost450Lines(t *testing.T) {
	pad := func(lines int) []byte {
		return []byte(lamp + strings.Repeat("# more\n", lines-strings.Count(lamp, "\n")))
	}
	if _, err := Load("lamp.yaml", pad(450)); err != nil {
		t.Errorf("450 lines: %v", err)
	}
	want := "lamp.yaml:451: a profile has at most 450 lines, and this one has 451: move behavior into a Go block"
	if _, err := Load("lamp.yaml", pad(451)); err == nil || err.Error() != want {
		t.Errorf("451 lines: %v, want %s", err, want)
	}
	// A last line with no line end is still a line.
	if _, err := Load("lamp.yaml", append(pad(450), '#')); err == nil || err.Error() != want {
		t.Errorf("450 lines and a bit: %v, want %s", err, want)
	}
}

// yaml.v3 ends a line at more than a line feed, so a file could hide lines from
// the count. A line may end the way Windows ends it.
func TestALineEndsOnlyOneWay(t *testing.T) {
	for name, end := range map[string]string{"a lone carriage return": "\r", "U+0085": "\u0085", "U+2028": "\u2028", "U+2029": "\u2029"} {
		_, err := Load("lamp.yaml", []byte("name: lamp\n# pad"+end+"# pad"+lamp[len("name: lamp"):]))
		if want := "lamp.yaml:2: a line ends in a line feed here, and this one ends another way"; err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", name, err, want)
		}
	}
	if _, err := Load("lamp.yaml", []byte(strings.ReplaceAll(lamp, "\n", "\r\n"))); err != nil {
		t.Errorf("a file saved on Windows: %v", err)
	}
}

func TestAnExpressionHasAtMost200Characters(t *testing.T) {
	const from = "status.device.level > 90"
	long := func(n int) string {
		text := from + " or " + from + " or status.device.level > 1."
		return text + strings.Repeat("0", n-len(text))
	}
	load := func(n int) error {
		_, err := Load("lamp.yaml", []byte(strings.Replace(lamp, "when: "+from, "when: "+long(n), 1)))
		return err
	}
	if err := load(200); err != nil {
		t.Errorf("200 characters: %v", err)
	}
	want := "lamp.yaml:49: an expression has at most 200 characters, and this one has 201: use a Go block"
	if err := load(201); err == nil || err.Error() != want {
		t.Errorf("201 characters: %v, want %s", err, want)
	}
}

// One expression gives one value: it cannot name a step on the way, hold two,
// or give a list or a group.
func TestAnExpressionGivesOneValue(t *testing.T) {
	const value = "value: status.device.level / 100"
	for _, b := range []broken{
		{"a step on the way", value, `value: "let x = status.device.level; x / 100"`, []string{"lamp.yaml:50: an expression gives one value: it holds no let and no ;"}},
		{"two values", value, `value: "status.device.level; status.device.level"`, []string{"lamp.yaml:50: an expression gives one value: it holds no let and no ;"}},
		{"a list", value, `value: "[status.device.level, 1]"`, []string{"lamp.yaml:50: this expression does not work: expected number, but got a list"}},
		{"a group", value, `value: status.device`, []string{"lamp.yaml:50: this expression does not work: expected number, but got a group"}},
	} {
		b.check(t)
	}
}

// There is no way to say "for each": not in an expression, whose engine has
// functions for it, and not in the file.
func TestAProfileHasNoLoops(t *testing.T) {
	const when = "when: status.device.level > 90"
	for name, expression := range map[string]string{
		"a function that walks a list": "any([1, 2], # > 1)",
		"another":                      "len(filter([1, 2], # > 1)) > 0",
		"a range":                      "status.device.level in 1..9",
		"a list from the state":        `"a" in status.device.tags`,
	} {
		_, err := Load("lamp.yaml", []byte(strings.Replace(lamp, when, "when: '"+expression+"'", 1)))
		if err == nil || !strings.HasPrefix(err.Error(), "lamp.yaml:49: ") {
			t.Errorf("%s: loaded, or no line named: %v", name, err)
		}
	}
	for _, key := range []string{"for_each", "repeat", "loop"} {
		broken{key, "    - name: wander\n", "    - name: wander\n      " + key + ": [1, 2]\n",
			[]string{fmt.Sprintf(`lamp.yaml:41: %q is not a setting of changes: it takes name, every, on_start, steps, events`, key)}}.check(t)
	}
}

// A profile holds all of itself: nothing is read from another file, and no part
// stands in for another.
func TestAProfileHasNoIncludes(t *testing.T) {
	const state = "    configuration: { device: { model: Lamp } }"
	for _, b := range []broken{
		{"a tag that includes", state, "    configuration: !include other.yaml", []string{"lamp.yaml:13: a profile cannot use !include: it holds everything it needs, with no includes or tags"}},
		{"an include setting", "label: Lamp\n", "label: Lamp\ninclude: other.yaml\n", []string{`lamp.yaml:3: "include" is not a setting of a profile: it takes name, label, spec`}},
		{"a profile it builds on", "  version: 1\n", "  version: 1\n  extends: other\n", []string{`lamp.yaml:5: "extends" is not a setting of spec: it takes version, manufacturer, model, component_type, boot_delay, models, state, uptime, faces, changes, managed`}},
		{"a part named for reuse", state, "    configuration: &conf { device: { model: Lamp } }", []string{"lamp.yaml:13: a profile cannot name a part with &conf to reuse it: write it out"}},
		{"a part reused", state, state + "\n    again: &a { b: 1 }\n    more: *a", []string{"lamp.yaml:14: a profile cannot name a part with &a to reuse it: write it out", "lamp.yaml:15: a profile cannot reuse a part with *a: write it out"}},
		{"a group merged in", state, "    configuration: { device: { model: Lamp, <<: { a: 1 } } }", []string{"lamp.yaml:13: a profile cannot merge one group into another with <<: write it out"}},
	} {
		b.check(t)
	}
}

func TestAProfileHasNoScripts(t *testing.T) {
	const pct = "Bright: ${let.pct}"
	for _, b := range []broken{
		{"a script setting", "    - name: wander\n", "    - name: wander\n      script: level = 1\n", []string{`lamp.yaml:41: "script" is not a setting of changes: it takes name, every, on_start, steps, events`}},
		{"a template", pct, "Bright: {{ .Level }}", []string{"lamp.yaml:51: a profile holds no templates: put a value in text as ${status.device.power}"}},
		{"code in text", pct, "Bright: ${status.device.level + 1}", []string{"lamp.yaml:51: there is no status.device.level + 1 in this profile's state"}},
	} {
		b.check(t)
	}
}

func TestAFileHoldsOneProfile(t *testing.T) {
	_, err := Load("lamp.yaml", []byte(lamp+"---\n"+lamp))
	if want := fmt.Sprintf("lamp.yaml:%d: one file holds one profile: start a new file for the next", strings.Count(lamp, "\n")+1); err == nil || err.Error() != want {
		t.Errorf("two profiles in a file: %v, want %s", err, want)
	}
}

// untested is every block of names with no file of its own, or no test of its
// own beside it, in dir.
func untested(names []string, dir string) []string {
	var out []string
	for _, name := range names {
		stem := filepath.Join(dir, "block_"+strings.ReplaceAll(name, "-", "_"))
		if _, err := os.Stat(stem + ".go"); err != nil {
			out = append(out, name+": no "+stem+".go")
		}
		if tests, err := os.ReadFile(stem + "_test.go"); err != nil || !strings.Contains(string(tests), "\nfunc Test") || !strings.Contains(string(tests), "use: "+name) {
			out = append(out, name+": no test that uses it in "+stem+"_test.go")
		}
	}
	return out
}

// A block is the only place behavior may live, so each has tests of its own.
func TestEveryBlockHasItsOwnTests(t *testing.T) {
	var names []string
	for name := range blocks {
		names = append(names, name)
	}
	if got := untested(names, "."); len(got) > 0 {
		t.Errorf("blocks with no tests:\n  %s", strings.Join(got, "\n  "))
	}
	if got := untested([]string{"wobble"}, "."); len(got) != 2 {
		t.Errorf("a block with no file and no test: %v, want both named", got)
	}
	files, err := filepath.Glob("block_*.go")
	if err != nil || len(files) != 2*len(blocks) {
		t.Errorf("%d block files for %d blocks, want one and its test for each: %v (%v)", len(files), len(blocks), files, err)
	}
}
