package profile

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// lamp is a small whole profile. A test that needs a broken one changes a line.
const lamp = `name: lamp
label: Lamp
spec:
  version: 1
  manufacturer: Acme
  model: Lamp
  component_type: lamp
  models:
    - { product: acme-lamp, model: Lamp }
  state:
    status:
      device: { power: "on", level: 40, dim: false, boot_epoch: 0, tags: [a, b] }
    configuration: { device: { model: Lamp } }
  uptime: { path: status.device.uptime, since: status.device.boot_epoch }
  faces:
    - name: http-api
      protocol: http
      port: 80
      summary: Lamp API
      routes:
        - match: GET /api/status
          summary: Lamp status
          document: { power: { from: status.device.power }, level: { from: status.device.level } }
        - match: POST /api/level
          summary: Set the level
          set: [{ field: level, kind: number, paths: [status.device.level] }]
          answer: { ok: true }
        - match: POST /api/reboot
          summary: Reboot
          restart_uptime: true
          reset: [status.device.level]
          answer: { ok: true }
    - name: snmp
      protocol: snmp
      port: 161
      summary: SNMP
      values:
        - { oid: 1.3.6.1.4.1.9.1.0, from: status.device.power }
  changes:
    - name: wander
      every: 30s
      steps:
        - use: drift
          with: { path: status.device.level, low: 0, high: 100, step: 5, decimals: 0 }
          when: status.device.power == "on"
          otherwise: 0
      events:
        - name: log
          when: status.device.level > 90
          let: { pct: { value: status.device.level / 100, decimals: 2 } }
          data: { text: { text: "Bright: ${let.pct}" } }
  managed: { reboot: POST /api/reboot }
`

func TestAWholeProfileLoads(t *testing.T) {
	s, err := Load("lamp.yaml", []byte(lamp))
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "lamp" || len(s.Interfaces) != 2 || len(s.HTTP) != 3 || len(s.Ticks) != 1 || s.Managed == nil || s.Surface == nil {
		t.Errorf("loaded %+v", s)
	}
}

// broken is one mistake: the text changed, and the line and words of the error.
type broken struct {
	name, old, now string
	want           []string
}

func (b broken) check(t *testing.T) {
	t.Helper()
	if strings.Count(lamp, b.old) != 1 {
		t.Fatalf("%s: %q is in the profile %d times, want once", b.name, b.old, strings.Count(lamp, b.old))
	}
	_, err := Load("lamp.yaml", []byte(strings.Replace(lamp, b.old, b.now, 1)))
	var found Problems
	if !errors.As(err, &found) {
		t.Errorf("%s: loaded, or an error with no lines: %v", b.name, err)
		return
	}
	if got, want := found.Error(), strings.Join(b.want, "\n"); got != want {
		t.Errorf("%s:\ngot\n%s\nwant\n%s", b.name, got, want)
	}
}

// Each mistake is refused with the file, the line and what is wrong.
func TestABrokenProfileIsRefusedNamingTheLine(t *testing.T) {
	const doc = "document: { power: { from: status.device.power }, level: { from: status.device.level } }"
	for _, b := range []broken{
		// The shape of the file.
		{"a group left open", "[a, b] }", "[a, b]", []string{"lamp.yaml:12: this is not YAML we can read: did not find expected ',' or '}'"}},
		{"a tab", "  model: Lamp\n", "\tmodel: Lamp\n", []string{"lamp.yaml:6: this is not YAML we can read: found a tab character that violates indentation"}},
		{"a setting it lacks", "  version: 1", "  version: 1\n  colour: red", []string{`lamp.yaml:5: "colour" is not a setting of spec: it takes version, manufacturer, model, component_type, boot_delay, models, state, uptime, faces, changes, managed`}},
		{"a setting left out", "label: Lamp\n", "", []string{`lamp.yaml:1: a profile needs "label"`}},
		{"a setting given twice", "label: Lamp\n", "label: Lamp\nlabel: Lamp\n", []string{`lamp.yaml:3: "label" is given twice in the same group`}},
		{"nothing under a setting", "label: Lamp\n", "label:\n", []string{`lamp.yaml:2: "label" has nothing under it`}},
		{"a number for text", "label: Lamp\n", "label: 7\n", []string{`lamp.yaml:2: "label" should be text: put quotes around 7`}},
		{"text for a number", "port: 80\n", "port: eighty\n", []string{`lamp.yaml:18: "port" should be a whole number`}},
		{"a list for a group", "managed: { reboot: POST /api/reboot }", "managed: [reboot]", []string{`lamp.yaml:52: "managed" should be a group of settings`}},
		{"another format version", "version: 1", "version: 2", []string{"lamp.yaml:4: this build reads version 1 of the format, not 2"}},
		{"a length of time with no unit", "every: 30s", `every: "30"`, []string{`lamp.yaml:41: "every" should be a length of time such as 30s or 15m, not "30"`}},
		// The state and what reads it.
		{"a path it lacks", "level: { from: status.device.level }", "level: { from: status.device.lvl }", []string{"lamp.yaml:23: there is no status.device.lvl in this profile's state"}},
		{"a path in text", "Bright: ${let.pct}", "Bright: ${status.device.lvl}", []string{"lamp.yaml:51: there is no status.device.lvl in this profile's state"}},
		{"a slot left open", "Bright: ${let.pct}", "Bright: ${let.pct", []string{"lamp.yaml:51: a ${ in this text is never closed with }"}},
		{"a let it lacks", "Bright: ${let.pct}", "Bright: ${let.percent}", []string{"lamp.yaml:51: there is no let.percent: the value named under let is pct"}},
		{"a request value where there is no request", doc, "document: { power: { from: request.power } }", []string{"lamp.yaml:23: request.power cannot be read here: only the events of a route that sets a field read the request"}},
		{"a request value in an answer", "paths: [status.device.level] }]\n          answer: { ok: true }", "paths: [status.device.level] }]\n          answer: { level: { from: request.level } }", []string{"lamp.yaml:27: request.level cannot be read here: only the events of a route that sets a field read the request"}},
		{"a list in text", "Bright: ${let.pct}", "Bright: ${status.device.tags}", []string{"lamp.yaml:51: status.device.tags holds a list, and this needs text or a number or true or false"}},
		{"a block's notes read", "since: status.device.boot_epoch }\n  faces", "since: status.sim.event }\n  faces", []string{"lamp.yaml:14: status.sim.event is where a block keeps its own notes: a profile cannot use it"}},
		{"a block's notes declared", "    configuration: {", "      sim: { event: x }\n    configuration: {", []string{"lamp.yaml:13: status.sim is where a block keeps its own notes: leave it out"}},
		{"a state name with a dot", "tags: [a, b]", `"a.b": 7`, []string{`lamp.yaml:12: a name in state is letters, digits and _, and starts with no digit, not "a.b"`}},
		{"an empty state name", "tags: [a, b]", `"": 7`, []string{`lamp.yaml:12: a name in state is letters, digits and _, and starts with no digit, not ""`}},
		{"a stored uptime", "tags: [a, b]", "uptime: 5", []string{"lamp.yaml:14: status.device.uptime is worked out, so state should not hold it too"}},
		{"a product's own state it lacks", "model: Lamp }\n  state", "model: Lamp, state: { status: { device: { colour: red } } } }\n  state", []string{"lamp.yaml:9: there is no status.device.colour in this profile's state"}},
		{"a product's own state of another kind", "model: Lamp }\n  state", "model: Lamp, state: { status: { device: { level: high } } } }\n  state", []string{"lamp.yaml:9: status.device.level holds a number, and this product gives it text"}},
		// Faces and routes.
		{"a protocol it cannot serve", "protocol: snmp", "protocol: ssh", []string{`lamp.yaml:34: a profile cannot serve "ssh": it serves http, snmp, websocket, icmp`, "lamp.yaml:37: values belongs on a face of protocol snmp, not ssh"}},
		{"no port", "      port: 80\n", "", []string{"lamp.yaml:16: a http face needs a port from 1 to 65535"}},
		{"two faces of one name", "- name: snmp", "- name: http-api", []string{"lamp.yaml:33: two faces are named http-api"}},
		{"a second http face", "    - name: snmp\n", "    - { name: admin, protocol: http, port: 8080, summary: Admin }\n    - name: snmp\n", []string{"lamp.yaml:33: a profile has one http face: its routes would be served on every one"}},
		{"a match that is not a route", "match: GET /api/status", "match: /api/status", []string{"lamp.yaml:21: /api/status is not a route: write it as GET /api/status"}},
		{"a route listed twice", "match: POST /api/level", "match: GET /api/status", []string{"lamp.yaml:24: route GET /api/status is listed twice"}},
		{"a route with no answer", "          reset: [status.device.level]\n          answer: { ok: true }\n", "          reset: [status.device.level]\n", []string{"lamp.yaml:28: route POST /api/reboot needs exactly one of document, page or answer", "lamp.yaml:51: reboot should name a route that sets no field, and no route here does that"}},
		{"a document that changes something", "          " + doc, "          reset: [status.device.level]\n          " + doc, []string{"lamp.yaml:23: a route that changes something gives an answer, not a document or a page"}},
		{"a page it lacks", doc, "page: lamp", []string{`lamp.yaml:23: there is no page named "lamp": the pages are kestrel-vroom`}},
		{"an action no block has", "reset: [status.device.level]", "do: wander.stop", []string{`lamp.yaml:31: no block of this profile can do "wander.stop"`}},
		{"a kind of field it lacks", "kind: number", "kind: slider", []string{`lamp.yaml:26: there is no kind of field "slider": the kinds are choice, flag, number, pattern`}},
		{"a field that sets the wrong kind", "paths: [status.device.level] }]", "paths: [status.device.power] }]", []string{"lamp.yaml:26: status.device.power holds text, and this needs a number"}},
		{"a pattern that does not work", "kind: number", `kind: pattern, pattern: "("`, []string{"lamp.yaml:26: this pattern does not work: missing closing ): `(`"}},
		{"a default its pattern refuses", "kind: number", `kind: pattern, pattern: "^[0-9]$", default: 12`, []string{"lamp.yaml:26: the default 12 does not fit the field's own pattern"}},
		{"a value that is not an OID", "oid: 1.3.6.1.4.1.9.1.0", "oid: sysName", []string{`lamp.yaml:38: "sysName" is not an OID: write its numbers with dots between them`}},
		{"a reboot that is no route", "reboot: POST /api/reboot }", "reboot: POST /api/level }", []string{"lamp.yaml:52: reboot should name a route that sets no field: POST /api/reboot"}},
		// Changes, blocks and expressions.
		{"a block it lacks", "use: drift", "use: wobble", []string{`lamp.yaml:43: there is no block named "wobble": the blocks are call, drift, meeting-signal, people-count, trip`}},
		{"a block's setting it lacks", "step: 5", "stride: 5", []string{`lamp.yaml:44: the drift block has no setting "stride": it takes path, low, high, step, decimals`, `lamp.yaml:44: the drift block needs "step"`}},
		{"a block's settings that disagree", "low: 0", "low: 200", []string{"lamp.yaml:44: low should be under high"}},
		{"a block's path of the wrong kind", "with: { path: status.device.level", "with: { path: status.device.power", []string{"lamp.yaml:44: status.device.power holds text, and this needs a number"}},
		{"another kind for otherwise", "otherwise: 0", `otherwise: "off"`, []string{"lamp.yaml:46: status.device.level holds a number, and otherwise gives text"}},
		{"otherwise with no when", "          when: status.device.power == \"on\"\n", "", []string{"lamp.yaml:45: otherwise is for a step with a when, whose block writes one value"}},
		{"an on that nothing says", "        - name: log\n", "        - name: log\n          on: [start]\n", []string{`lamp.yaml:49: nothing here says "start" happened: on is for a change whose block says so`}},
		{"an on that names nothing", "        - name: log\n", "        - name: log\n          on: []\n", []string{"lamp.yaml:49: on names what the event is sent for: list one, or leave it out"}},
		{"a change that does nothing", lamp[strings.Index(lamp, "      steps:"):strings.Index(lamp, "  managed:")], "", []string{"lamp.yaml:40: change wander does nothing: give it steps or events"}},
		{"an expression with a path it lacks", "when: status.device.level > 90", "when: status.device.lvl > 90", []string{"lamp.yaml:49: there is no status.device.lvl in this profile's state"}},
		{"an expression that compares unlike things", "when: status.device.level > 90", "when: status.device.power > 90", []string{"lamp.yaml:49: this expression does not work: invalid operation: > (mismatched types text and number)"}},
		{"an expression that is not one", "when: status.device.level > 90", "when: status.device.level >", []string{"lamp.yaml:49: this expression does not work: it ends too soon"}},
		{"an expression that does not say yes or no", "when: status.device.level > 90", "when: status.device.level + 1", []string{"lamp.yaml:49: this expression does not work: expected true or false, but got number"}},
	} {
		b.check(t)
	}
}

// yaml.v3 often names the start of the group a mistake is in. We name the line
// the file stops being YAML on.
func TestTextThatIsNotYAMLIsRefusedOnTheLineItStops(t *testing.T) {
	for _, c := range []struct {
		name, text string
		line       int
	}{
		{"a tab", "a:\n  b: 1\n\tc: 2\nd: 1\n", 3},
		{"a group left open", "a: 1\nb: 2\nc: { d: 1\ne: 2\nf: 3\n", 3},
		{"a second colon", "a: 1\nb: 2\nc: d: e\nf: 1\n", 3},
		{"a quote left open", "a: 1\nb: 2\nc: \"xx\nf: 1\n", 3},
		{"a name with no colon", "a: 1\nb: 2\nccc\nf: 1\n", 3},
		{"a line at no level, deep in a group", "a:\n  b:\n    - c: 1\n      d: 2\n     e: 3\nf: 1\n", 5},
		{"a setting among a list", "a: 1\nb:\n  - c\n  d: 3\nf: 1\n", 4},
		{"text after a quote", "a: 1\nb: 1\nc: \"x\" y\nd: 1\n", 3},
		{"a part no line named", "a: 1\nb: 1\nc: *x\nd: 1\n", 3},
		{"the first line", "a: b: c\nd: 1\n", 1},
	} {
		_, err := Load("x.yaml", []byte(c.text))
		if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("x.yaml:%d: this is not YAML we can read: ", c.line)) {
			t.Errorf("%s: %v, want line %d", c.name, err, c.line)
		}
	}
	if _, err := Load("x.yaml", nil); err == nil || err.Error() != "x.yaml:1: the file is empty" {
		t.Errorf("an empty file: %v", err)
	}
}

// Every mistake is listed at once, so an author fixes them in one go.
func TestEveryMistakeIsListedInLineOrder(t *testing.T) {
	text := strings.NewReplacer("use: drift", "use: wobble", "from: status.device.power }, level", "from: status.device.pwr }, level", "kind: number", "kind: slider").Replace(lamp)
	_, err := Load("lamp.yaml", []byte(text))
	var lines []int
	var found Problems
	if errors.As(err, &found) {
		for _, p := range found {
			lines = append(lines, p.Line)
		}
	}
	if fmt.Sprint(lines) != "[23 26 43]" {
		t.Errorf("lines %v of %v", lines, err)
	}
}

func TestADirectoryHoldsOneProfileToAFileNamedForIt(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	got, err := LoadDir(fstest.MapFS{"lamp.yaml": file(lamp), "bulb.yaml": file(strings.Replace(lamp, "name: lamp", "name: bulb", 1))})
	if err != nil || len(got) != 2 || got[0].Name != "bulb" || got[1].Name != "lamp" {
		t.Fatalf("two profiles: %v, %v", got, err)
	}
	for name, c := range map[string]struct {
		files fstest.MapFS
		want  string
	}{
		"named for another": {fstest.MapFS{"light.yaml": file(lamp)}, "light.yaml:1: a file is named for its profile: this one holds lamp"},
		"not a profile":     {fstest.MapFS{"notes.txt": file("x")}, "notes.txt:1: this directory holds profiles only, each one .yaml file"},
		"broken":            {fstest.MapFS{"lamp.yaml": file(strings.Replace(lamp, "version: 1", "version: 9", 1))}, "lamp.yaml:4: this build reads version 1 of the format, not 9"},
	} {
		if _, err := LoadDir(c.files); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

// The simulation page teaches the format with a profile and a mistake in it.
// Both are held to the loader here, so the page cannot go stale.
func TestThePagesExampleLoadsAndItsMistakeReadsAsShown(t *testing.T) {
	page, err := os.ReadFile("../../docs/src/content/docs/concepts/collection/simulation.mdx")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(page), "### Writing a component as a profile\n")
	_, rest, okYAML := strings.Cut(section, "```yaml\n")
	example, rest, okEnd := strings.Cut(rest, "```\n")
	_, rest, okText := strings.Cut(rest, "```text\n")
	mistake, _, okShown := strings.Cut(rest, "\n```")
	if !ok || !okYAML || !okEnd || !okText || !okShown {
		t.Fatal("the page has no profile and no mistake to show")
	}
	if _, err := Load("acme-lamp.yaml", []byte(example)); err != nil {
		t.Errorf("the page's profile: %v", err)
	}
	if _, err := Load("acme-lamp.yaml", []byte(strings.Replace(example, "from: status.lamp.warmth", "from: status.lamp.warmht", 1))); err == nil || err.Error() != mistake {
		t.Errorf("the page's mistake reads %v, and the page shows %s", err, mistake)
	}
}
