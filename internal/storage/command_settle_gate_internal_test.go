package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A settle delay and a through value gate settlement (#2891, the architect's
// rulings of 2026-11-29, option A): a command settles when its value matches,
// the instance was confirmed by a complete read at or after issue plus the
// delay, and, with a through value, that value was observed since issue.
// Within the window anything short of that is pending; past it a command
// with a through value never settles on an old matching value, and each
// missing piece times out saying which.
func TestGatedVerdict(t *testing.T) {
	t.Parallel()
	issued := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	at := func(s int) *time.Time { v := issued.Add(time.Duration(s) * time.Second); return &v }
	five := 5
	delay := settleGate{After: &five}
	reboot := settleGate{After: &five, Through: json.RawMessage(`"off"`)}
	for _, tc := range []struct {
		name        string
		gate        settleGate
		match       bool
		confirmed   *time.Time
		throughSeen bool
		now         int
		want        Settlement
		reason      string
	}{
		{"a match confirmed after the delay", delay, true, at(6), false, 7, SettlementSettled, ""},
		{"a match confirmed only inside the delay", delay, true, at(3), false, 7, SettlementPending, ""},
		{"a match confirmed at the delay's end", delay, true, at(5), false, 7, SettlementSettled, ""},
		{"a match never confirmed past the window", delay, true, at(3), false, 61, SettlementFailed, "not confirmed by a complete read 5 s or more after issue"},
		{"no match past the window", delay, false, at(30), false, 61, SettlementFailed, ""},
		{"a reboot seen off then on, confirmed after the delay", reboot, true, at(8), true, 9, SettlementSettled, ""},
		{"a reboot on the pre-reboot on, no off seen", reboot, true, at(8), false, 9, SettlementPending, ""},
		{"a reboot on the pre-reboot on, past the window", reboot, true, at(55), false, 61, SettlementFailed, `no "off" observed since issue`},
		{"a reboot seen off, its on confirmed only inside the delay", reboot, true, at(4), true, 9, SettlementPending, ""},
		{"a reboot still off past the window", reboot, false, at(55), true, 61, SettlementFailed, ""},
	} {
		got, reason := gatedVerdict(tc.gate, tc.match, tc.confirmed, at(0), tc.throughSeen, issued, 60, issued.Add(time.Duration(tc.now)*time.Second))
		if got != tc.want || !strings.Contains(reason, tc.reason) || (tc.reason == "" && reason != "") {
			t.Errorf("%s: %s %q, want %s %q", tc.name, got, reason, tc.want, tc.reason)
		}
	}
}

// A delayed command waits for the outpost to report running it (#4176): a
// read before that may be older than the command.
func TestGatedVerdictWaitsForTheRun(t *testing.T) {
	t.Parallel()
	issued := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	at := func(s int) *time.Time { v := issued.Add(time.Duration(s) * time.Second); return &v }
	zero := 0
	gate := settleGate{After: &zero}
	for _, tc := range []struct {
		name           string
		confirmed, ran *time.Time
		now            int
		want           Settlement
		reason         string
	}{
		{"not run yet", at(3), nil, 7, SettlementPending, ""},
		{"never run, past the window", at(3), nil, 61, SettlementFailed, "the outpost never reported running it"},
		{"read before it ran", at(3), at(4), 7, SettlementPending, ""},
		{"read after it ran", at(5), at(4), 7, SettlementSettled, ""},
	} {
		got, reason := gatedVerdict(gate, true, tc.confirmed, tc.ran, false, issued, 60, issued.Add(time.Duration(tc.now)*time.Second))
		if got != tc.want || !strings.Contains(reason, tc.reason) || (tc.reason == "" && reason != "") {
			t.Errorf("%s: %s %q, want %s %q", tc.name, got, reason, tc.want, tc.reason)
		}
	}
}

// A settle delay sits below the window, and a value map maps a value param's
// value to the value it intends, a value it must pass through on the way,
// and its own delay (#2891): every key a value the param allows, every
// intended and through value one the target accepts, a through unlike its
// intended, and only on a type with a value param.
func TestCheckSettleAfterAndValueMap(t *testing.T) {
	t.Parallel()
	ten := 10
	for _, tc := range []struct {
		name    string
		after   *int
		window  int
		refused string
	}{
		{"none", nil, 60, ""},
		{"below the window", &ten, 60, ""},
		{"at the window", &ten, 10, "settle_after_seconds must be below the settle window"},
		{"negative", func() *int { v := -1; return &v }(), 60, "settle_after_seconds must be 0 or more"},
	} {
		err := checkSettleAfter("settle_after_seconds", tc.after, tc.window)
		if tc.refused == "" && err != nil || tc.refused != "" && (!errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused)) {
			t.Errorf("settle after, %s: err = %v, want %q", tc.name, err, tc.refused)
		}
	}
	prop := json.RawMessage(`{"type": "string", "enum": ["on", "off", "reboot"]}`)
	onOff := valueTarget{Lane: "property", DataType: "string", Validation: json.RawMessage(`{"enum": ["on", "off"]}`)}
	for _, tc := range []struct {
		name, valueMap, valueParam string
		refused                    string
	}{
		{"none", "", "", ""},
		{"a reboot", `{"reboot": {"intended": "on", "through": "off", "settle_after_seconds": 10}}`, "state", ""},
		{"without a value param", `{"reboot": {"intended": "on"}}`, "", "value_map needs a value_param"},
		{"a key the param refuses", `{"cycle": {"intended": "on"}}`, "state", `value_map key "cycle" is not a value param "state" allows`},
		{"no intended value", `{"reboot": {"through": "off"}}`, "state", `value_map "reboot" names no intended value`},
		{"an intended value the target refuses", `{"reboot": {"intended": "up"}}`, "state", `value_map "reboot" intends "up", which the target refuses`},
		{"a through value the target refuses", `{"reboot": {"intended": "on", "through": "down"}}`, "state", `value_map "reboot" passes through "down", which the target refuses`},
		{"a through value equal to the intended", `{"reboot": {"intended": "on", "through": "on"}}`, "state", `value_map "reboot" passes through its own intended value`},
		{"a delay at the window", `{"reboot": {"intended": "on", "settle_after_seconds": 60}}`, "state", "value_map \"reboot\" settle_after_seconds must be below the settle window"},
		{"an unknown field", `{"reboot": {"intended": "on", "via": "off"}}`, "state", "value_map"},
	} {
		err := checkValueMap(json.RawMessage(tc.valueMap), tc.valueParam, prop, onOff, 60)
		if tc.refused == "" && err != nil || tc.refused != "" && (!errors.Is(err, ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused)) {
			t.Errorf("value map, %s: err = %v, want %q", tc.name, err, tc.refused)
		}
	}
	// A through value is observed on the property lane, so a metric target
	// takes none.
	level := valueTarget{Lane: "metric", DataType: "float"}
	if err := checkValueMap(json.RawMessage(`{"reboot": {"intended": 1, "through": 0}}`), "state", prop, level, 60); !errors.Is(err, ErrCommandTypeInvalid) ||
		!strings.Contains(err.Error(), "passes through a value only on a property target") {
		t.Errorf("a through value on a metric target: err = %v, want refused", err)
	}
	// A value param's enum may carry a value the target refuses when the value
	// map maps it to one it accepts.
	schema := `{"type": "object", "required": ["state"], "properties": {"state": ` + string(prop) + `}}`
	if err := checkValueParam([]byte(schema), "state", "", onOff, json.RawMessage(`{"reboot": {"intended": "on"}}`)); err != nil {
		t.Errorf("reboot mapped to on: %v", err)
	}
	if err := checkValueParam([]byte(schema), "state", "", onOff, nil); err == nil || !strings.Contains(err.Error(), `"reboot", which the target refuses`) {
		t.Errorf("reboot unmapped: err = %v, want refused", err)
	}
}
