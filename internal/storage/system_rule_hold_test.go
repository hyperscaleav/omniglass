package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a rule over a list does when it cannot answer is the same whether a
// system is evaluated in the tick's batch or on its own (#3696). An error while
// it runs (the first of an empty list) holds: its open alarm stays, none
// opens, and the system's other rules still answer. A component that does not
// report the key is left out of a list over the whole system, and holds a rule
// that names its slot, which needs every component there to answer.
func TestARuleThatCannotAnswerHoldsOnBothPaths(t *testing.T) {
	t.Parallel()
	for path, evaluate := range map[string]func(*sysAlarmFixture) error{
		"in the batch": func(f *sysAlarmFixture) error { _, err := f.gw.CalcTick(f.ctx); return err },
		"on its own":   func(f *sysAlarmFixture) error { return f.gw.SweepStandardRules(f.ctx, time.Now()) },
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.slot(t, "fans", 0)
			f.component(t, "rack-fan")
			join := func(name string) {
				t.Helper()
				if err := f.gw.AddMember(f.ctx, "", "room-101", name, f.all, f.all, f.all, f.all); err != nil {
					t.Fatal(err)
				}
			}
			warm := func(name string, v float64) {
				t.Helper()
				if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: name,
					Key: "temperature", Value: v, TS: time.Now()}}); err != nil {
					t.Fatal(err)
				}
			}
			open := func(when, want string) {
				t.Helper()
				if err := evaluate(f); err != nil {
					t.Fatal(err)
				}
				got := strings.Join(f.rows(t, `select r.name from alarm a join system_event_rule r on r.id = a.system_event_rule_id
					where a.system_id = $1::uuid and a.cleared_at is null and r.namespace = 'local' order by 1`, f.sysID), " ")
				if got != want {
					t.Fatalf("%s: open alarms %q, want %q", when, got, want)
				}
			}
			f.rule(t, "any-hot", `any(unslotted, #["temperature"] > 30)`, "")
			f.rule(t, "first-hot", `unslotted[0]["temperature"] > 30`, "")
			f.rule(t, "slot-hot", `any(slot.fans.members, #["temperature"] > 30)`, "")

			open("an empty list", "")
			join("rack-fan")
			warm("rack-fan", 40)
			open("rack-fan at 40", "any-hot first-hot")
			f.component(t, "aux-fan") // first by name, and it reports no temperature
			join("aux-fan")
			open("a component that reports none joins", "any-hot first-hot")
			if err := f.gw.RemoveMember(f.ctx, "", "room-101", "rack-fan", f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			open("the list is empty again", "first-hot")
			join("rack-fan")
			warm("rack-fan", 20)
			open("rack-fan at 20", "")

			f.fill(t, "room-101", "fans", "fan-1")
			f.fill(t, "room-101", "fans", "fan-2")
			warm("fan-1", 40)
			open("one of the slot's two reports none", "")
			warm("fan-2", 20)
			open("both report", "slot-hot")
		})
	}
}
