package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system alarm's root is its own system's alarm (#3209), which names no
// component. A notification suppressed as its consequence, and the system's
// health when the consequence alone moves it, both name that root (#3200
// review, finding 6): a root is not dropped for having no component.
func TestASystemConsequenceNamesItsSystemRoot(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	room, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "root-room"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	// The root is an info alarm, which moves no health, so the consequence
	// alone moves the room and its health names the root as the cause.
	var rootID, kidID string
	if err := conn.QueryRow(f.ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key)
		values ('system', $1::uuid, 'info', 'Routing mismatch', 'routing') returning id::text`, room.ID).Scan(&rootID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(f.ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, root_alarm_id)
		values ('system', $1::uuid, 'high', 'No picture', 'no-picture', $2::uuid) returning id::text`, room.ID, rootID).Scan(&kidID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into notification (alarm_id, system_id, transition, rule_name, type_name, target_name, status, last_error)
		values ($1::uuid, $2::uuid, 'raised', 'page-on-call', 'webhook', 'on-call', 'suppressed', $3)`, kidID, room.ID, storage.ConsequenceSuppressed); err != nil {
		t.Fatal(err)
	}

	var ns struct {
		Notifications []struct {
			RootAlarm *struct {
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"root_alarm"`
		} `json:"notifications"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/notifications?alarm="+kidID, nil, http.StatusOK), &ns); err != nil {
		t.Fatal(err)
	}
	if len(ns.Notifications) != 1 || ns.Notifications[0].RootAlarm == nil || ns.Notifications[0].RootAlarm.ID != rootID ||
		ns.Notifications[0].RootAlarm.Message != "Routing mismatch" {
		t.Fatalf("notifications = %+v, want the suppressed row naming its system root %s", ns.Notifications, rootID)
	}

	// The raw inserts skip the write path that recomputes health, and the
	// health read serves what was recorded (#3656), so a write that does
	// recompute runs first: declaring a slot that matters to nothing.
	f.c.do(f.owner, http.MethodPatch, "/systems/root-room/slots/spare", map[string]any{"label": "Spare", "impact": "none"}, http.StatusOK)

	var h struct {
		Cause     string `json:"cause"`
		RootAlarm *struct {
			ID string `json:"id"`
		} `json:"root_alarm"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/systems/root-room/health", nil, http.StatusOK), &h); err != nil {
		t.Fatal(err)
	}
	if h.RootAlarm == nil || h.RootAlarm.ID != rootID {
		t.Fatalf("health cause %q root %+v, want the system root %s", h.Cause, h.RootAlarm, rootID)
	}
}
