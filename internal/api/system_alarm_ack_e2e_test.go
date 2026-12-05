package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system's own alarm is acknowledged on the system (Fred's ruling on
// #3200), gated by alarm:acknowledge resolved on the system tier: a caller
// whose acknowledgement reaches the room records it, one who reads the room
// but acknowledges elsewhere is refused, and one who cannot read the room is
// answered as if there were none.
func TestASystemAlarmIsAcknowledgedOnItsSystem(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ('room-acker', false, '{"system:read","alarm:acknowledge","alarm:snooze"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	room, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "ack-room"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "ack-other"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	var alarmID string
	if err := conn.QueryRow(f.ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key) values ('system', $1::uuid, 'high', 'room fault', 'room') returning id::text`, room.ID).Scan(&alarmID); err != nil {
		t.Fatal(err)
	}
	conn.Close(f.ctx)
	acker := userWithGrants(t, f.ctx, f.dsn, "room-acker-in", []grant{{role: "room-acker", scopeKind: "system", scopeID: room.ID}})
	elsewhere := userWithGrants(t, f.ctx, f.dsn, "room-acker-out", []grant{
		{role: "room-acker", scopeKind: "system", scopeID: other.ID},
		{role: "viewer", scopeKind: "all"},
	})
	blind := userWithGrants(t, f.ctx, f.dsn, "room-acker-blind", []grant{{role: "room-acker", scopeKind: "system", scopeID: other.ID}})
	path := "/systems/ack-room/alarms/" + alarmID + ":acknowledge"
	f.c.do(blind, http.MethodPost, path, nil, http.StatusNotFound)
	f.c.do(elsewhere, http.MethodPost, path, nil, http.StatusForbidden)
	var got struct {
		Acknowledged   bool   `json:"acknowledged"`
		AcknowledgedBy string `json:"acknowledged_by"`
		System         string `json:"system"`
	}
	if err := json.Unmarshal(f.c.do(acker, http.MethodPost, path, nil, http.StatusOK), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Acknowledged || got.AcknowledgedBy != "room-acker-in" || got.System != "ack-room" {
		t.Fatalf("acknowledged = %+v, want it recorded by room-acker-in on ack-room", got)
	}
	// Snoozed on the system too (#3211), under alarm:snooze on its tier.
	snooze := "/systems/ack-room/alarms/" + alarmID + ":snooze"
	f.c.do(elsewhere, http.MethodPost, snooze, map[string]any{"duration": "1h"}, http.StatusForbidden)
	var sn struct {
		SnoozedUntil *string `json:"snoozed_until"`
	}
	if err := json.Unmarshal(f.c.do(acker, http.MethodPost, snooze, map[string]any{"duration": "1h"}, http.StatusOK), &sn); err != nil {
		t.Fatal(err)
	}
	if sn.SnoozedUntil == nil {
		t.Fatal("the snoozed system alarm reads no snoozed_until")
	}
	f.c.do(acker, http.MethodPost, "/systems/ack-room/alarms/"+alarmID+":unsnooze", nil, http.StatusOK)
}
