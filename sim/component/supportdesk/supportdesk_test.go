package supportdesk

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

// It pushes only what changed, and it has a face to poll: the health check that
// shows a quiet desk is still up.
func TestTheDeskPushesOnChangeAndAnswersAHealthCheck(t *testing.T) {
	s := Spec()
	if s.Push == nil || !s.Push.OnChange || s.Push.Key != "support-space-id" {
		t.Fatalf("push face = %+v, want one on change keyed by support-space-id", s.Push)
	}
	f := spectest.NewFake(s, Name)
	var doc struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Uptime  *int64 `json:"uptime"`
		Account string `json:"account_id"`
	}
	res := s.HTTP[0].Handle(f, spec.HTTPRequest{})
	raw, ok := res.Body.([]byte)
	if !ok {
		raw, _ = json.Marshal(res.Body)
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Status != "ok" || doc.Version != Rows[0].Version || doc.Uptime == nil || doc.Account != "support-lab-account" {
		t.Errorf("health = %s (%v)", raw, err)
	}
}

// rooms is a world that places two systems, with a problem in one.
type rooms struct{ spec.Rooms }

func (rooms) Place(system string) (calendar.Room, bool) {
	return calendar.Room{Room: system}, system != "sys-elsewhere"
}
func (rooms) State(r calendar.Room) calendar.RoomState {
	return calendar.RoomState{Impaired: r.Room == "sys-bad"}
}

func TestATicketIsOpenWhileSomethingIsWrong(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	f.RoomsRead = rooms{}
	for system, want := range map[string]string{"sys-bad": "open", "sys-good": "none", "sys-elsewhere": "none"} {
		r, err := Spec().Push.Record(f, system)
		if err != nil || len(r.Metrics) != 0 || len(r.Properties) != 1 || r.Properties["support-ticket-state"] != want {
			t.Errorf("%s: record %+v (%v), want support-ticket-state %s alone", system, r, err, want)
		}
	}
}
