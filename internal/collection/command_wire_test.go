package collection

import (
	"encoding/json"
	"reflect"
	"testing"
)

// olderDelivery is the part of a command that holds endpoints as an outpost
// from before #4165 reads it: it has no hold_reason.
type olderDelivery struct {
	ID            int64    `json:"id"`
	Disruptive    bool     `json:"disruptive,omitempty"`
	QuietSeconds  int      `json:"quiet_seconds,omitempty"`
	HoldSeconds   int      `json:"hold_seconds,omitempty"`
	HoldEndpoints []string `json:"hold_endpoints,omitempty"`
}

// The word for why endpoints are held is an extra: an older outpost reads what
// a newer server sends and holds the same, and a newer outpost reads what an
// older server sends and has no word to say.
func TestTheHoldReasonBreaksNoOlderOutpostOrServer(t *testing.T) {
	t.Parallel()
	older := olderDelivery{ID: 7, Disruptive: true, QuietSeconds: 10, HoldSeconds: 120, HoldEndpoints: []string{"ep-1"}}
	newer := CommandDelivery{ID: 7, Disruptive: true, QuietSeconds: 10, HoldSeconds: 120, HoldReason: "power", HoldEndpoints: []string{"ep-1"}}

	raw, err := json.Marshal(newer)
	if err != nil {
		t.Fatal(err)
	}
	var got olderDelivery
	if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, older) {
		t.Errorf("an older outpost read %s as %+v, %v; want %+v", raw, got, err, older)
	}

	if raw, err = json.Marshal(older); err != nil {
		t.Fatal(err)
	}
	var back CommandDelivery
	newer.HoldReason = ""
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, newer) {
		t.Errorf("a newer outpost read %s as %+v, %v; want %+v", raw, back, err, newer)
	}
}
