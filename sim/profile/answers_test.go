package profile

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

func lampWith(t *testing.T, pairs ...string) *spectest.Fake {
	t.Helper()
	s, err := Load("lamp.yaml", []byte(strings.NewReplacer(pairs...).Replace(lamp)))
	if err != nil {
		t.Fatal(err)
	}
	return spectest.NewFake(s, "acme-lamp")
}

func ask(t *testing.T, f *spectest.Fake, match, body string) (int, string) {
	t.Helper()
	req := spec.HTTPRequest{Raw: []byte(body)}
	_ = json.Unmarshal(req.Raw, &req.Body)
	for _, r := range f.Spec.HTTP {
		if r.Match == match {
			res := r.Handle(f, req)
			raw, ok := res.Body.([]byte)
			if !ok {
				raw = []byte(jsonOf(t, res.Body))
			}
			return max(res.Status, 200), strings.Join(strings.Fields(string(raw)), "")
		}
	}
	t.Fatalf("no route %s", match)
	return 0, ""
}

// A document keeps the order it is written in, the kind of each value, and text
// as it is.
func TestADocumentIsWrittenAsTheProfileOrdersIt(t *testing.T) {
	f := lampWith(t, "document: { power: { from: status.device.power }, level: { from: status.device.level } }",
		`document: { z: { from: status.device.level }, a: [{ from: status.device.dim }, 2, "<b>&", ~x], m: { t: { text: "at ${status.device.level}, ${ status.device.power }" }, e: {} } }`)
	if _, got := ask(t, f, "GET /api/status", ""); got != `{"z":40,"a":[false,2,"<b>&","~x"],"m":{"t":"at40,on","e":{}}}` {
		t.Error(got)
	}
	// A number is never answered as text, whatever was written there.
	_ = f.Write("status.device.level", "high")
	if _, got := ask(t, f, "GET /api/status", ""); !strings.HasPrefix(got, `{"z":0,`) {
		t.Error(got)
	}
}

func TestARouteSetsRestartsAndResets(t *testing.T) {
	f := lampWith(t)
	if code, got := ask(t, f, "POST /api/level", `{"level":70}`); code != 200 || got != `{"ok":true}` || spec.Int(f, "status.device.level") != 70 {
		t.Errorf("set the level: %d %s, level %v", code, got, f.Read("status.device.level"))
	}
	if code, _ := ask(t, f, "POST /api/level", `{"level":"high"}`); code != 400 || spec.Int(f, "status.device.level") != 70 {
		t.Errorf("a level that is no number: %d, level %v", code, f.Read("status.device.level"))
	}
	before := len(f.Writes)
	ask(t, f, "POST /api/reboot", "")
	if spec.Int(f, "status.device.level") != 40 || f.Read("status.device.boot_epoch") != f.Clock.Unix() || len(f.Writes) != before+1 {
		t.Errorf("a reboot: level %v, boot epoch %v, in %d writes", f.Read("status.device.level"), f.Read("status.device.boot_epoch"), len(f.Writes)-before)
	}
	// A platform's reboot is the same one.
	_ = f.Write("status.device.level", 5)
	_ = f.WriteMany(f.Spec.Managed.Reboot(f)...)
	if spec.Int(f, "status.device.level") != 40 {
		t.Errorf("a platform's reboot left the level at %v", f.Read("status.device.level"))
	}
}

// An event a route sends may quote the request: the text as it was sent, or on
// its own the value the component kept.
func TestARoutesEventQuotesTheRequest(t *testing.T) {
	f := lampWith(t, "set: [{ field: level, kind: number, paths: [status.device.level] }]",
		`set: [{ field: level, kind: pattern, pattern: "^[0-9]+$", paths: [status.device.level], default: 12 }]
          events: [{ name: log, data: { kept: { from: request.level }, sent: { text: "${request.level}" } } }]`)
	ask(t, f, "POST /api/level", `{"level":"007"}`)
	ask(t, f, "POST /api/level", `{}`)
	if got := jsonOf(t, f.Events); got != `[{"Name":"log","Data":"{\"kept\":7,\"sent\":\"007\"}"},{"Name":"log","Data":"{\"kept\":12,\"sent\":\"12\"}"}]` {
		t.Error(got)
	}
}

func TestASimulatedProductLaysItsStateOverTheProfiles(t *testing.T) {
	s, err := Load("lamp.yaml", []byte(strings.Replace(lamp, "    - { product: acme-lamp, model: Lamp }\n",
		"    - { product: acme-lamp, model: Lamp }\n    - { product: acme-lamp-2, model: Lamp 2, state: { status: { device: { level: 90 } } } }\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	for product, level := range map[string]string{"acme-lamp": "40", "acme-lamp-2": "90"} {
		if _, got := ask(t, spectest.NewFake(s, product), "GET /api/status", ""); got != `{"power":"on","level":`+level+`}` {
			t.Errorf("%s: %s", product, got)
		}
	}
}

func TestAnSNMPFaceAnswersItsSystemGroupAndItsValues(t *testing.T) {
	f := lampWith(t, "      values:\n", "      system: { descr: configuration.device.model, uptime: status.device.uptime }\n      values:\n")
	_ = f.Write("status.device.uptime", 7)
	got := map[string]string{}
	for _, o := range f.Spec.Surface(f).OIDs {
		got[o.Path] = fmt.Sprint(o.Get())
	}
	if got["configuration.device.model"] != "Lamp" || got["status.device.uptime"] != "700" || got["status.device.power"] != "on" {
		t.Errorf("served %v", got)
	}
}

func TestAPlatformReadsAndSetsTheVolume(t *testing.T) {
	f := lampWith(t, "managed: { reboot", "managed: { volume: { paths: [status.device.level], out_of: 50 }, reboot")
	if v, ok := f.Spec.Managed.Volume(f); !ok || v != 0.8 {
		t.Errorf("read %v, want 0.8 of 50", v)
	}
	if got := f.Spec.Managed.SetVolume(f, 0.33); len(got) != 1 || got[0] != (surface.Change{Path: "status.device.level", Value: int64(17)}) {
		t.Errorf("set %v", got)
	}
}

// The steps of a change run in order, each seeing what the ones before it wrote,
// and one whose when does not hold writes its otherwise.
func TestAStepSeesTheOnesBeforeItAndWritesItsOtherwise(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: meeting-signal, with: { path: status.word, present: busy, absent: free } }
        - { use: drift, when: 'status.word == "busy"', otherwise: -1, with: { path: status.n, low: 10, high: 20, step: 100, decimals: 0 } }
        - { use: drift, when: status.n < 0, with: { path: status.m, low: 5, high: 6, step: 100, decimals: 0 } }
`)
	b.turn(calendar.RoomState{HasCalendar: true})
	b.want("status.n", -1)
	if m := spec.Float(b, "status.m"); m < 5 {
		t.Errorf("the third step did not see the second's write: %v", m)
	}
	_ = b.Write("status.m", 0)
	b.turn(meeting)
	if n := spec.Float(b, "status.n"); n < 10 {
		t.Errorf("the second step did not see the first's write: %v", n)
	}
	b.want("status.m", 0)
	if len(b.Writes) != 3 { // two turns and the test's own
		t.Errorf("%d writes, want one a turn", len(b.Writes))
	}
}

// An event has its own condition and values it works out for its text.
func TestAnEventIsSentWhenItsConditionHolds(t *testing.T) {
	b := benchOf(t, `      events:
        - name: log
          when: status.n >= 2
          let:
            part: { value: 100 * status.n / 3, decimals: 1 }
            word: { value: 'status.on ? "yes" : "no"' }
          data: { text: { text: "${let.part}% ${let.word}" }, n: { from: status.n } }
`)
	if got := b.turn(spectest.IdleRoom()); len(got) != 0 {
		t.Errorf("sent %q with its condition not met", got)
	}
	_ = b.Write("status.n", 2)
	if got := b.turn(spectest.IdleRoom()); len(got) != 1 || got[0] != `log {"text":"66.7% no","n":2}` {
		t.Errorf("sent %q", got)
	}
}
