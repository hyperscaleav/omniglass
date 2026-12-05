package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The fleet queue opens for component:read or system:read, each row read on
// its own tier (Fred's ruling on #3200): a rooms-only role sees the systems'
// own alarms and no device's, a devices-only role the devices' and no
// system's.
func TestTheFleetQueueOpensOnEitherTierAndFiltersEachRowByItsOwn(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	// The roles exist before the first request builds the role index.
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`insert into role (name, official, permissions, inherits) values ('rooms-only', false, '{"system:read"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('devices-only', false, '{"component:read"}', '{}')`,
	} {
		if _, err := conn.Exec(f.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close(f.ctx)
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "tier-room"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	f.component("tier-disp", f.display)
	conn2, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn2.Exec(f.ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key) values ('system', $1::uuid, 'high', 'room fault', 'room')`, sys.ID); err != nil {
		t.Fatal(err)
	}
	conn2.Close(f.ctx)
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "tier-disp", storage.AlarmSpec{Severity: "high", Message: "device fault", DedupKey: "device"}); err != nil {
		t.Fatal(err)
	}
	rooms := userWithGrants(t, f.ctx, f.dsn, "tier-rooms", []grant{{role: "rooms-only", scopeKind: "all"}})
	devices := userWithGrants(t, f.ctx, f.dsn, "tier-devices", []grant{{role: "devices-only", scopeKind: "all"}})
	messages := func(tok string) []string {
		t.Helper()
		var out struct {
			Alarms []struct {
				Message string `json:"message"`
			} `json:"alarms"`
		}
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/alarms", nil, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		var ms []string
		for _, a := range out.Alarms {
			ms = append(ms, a.Message)
		}
		return ms
	}
	if got := messages(rooms); len(got) != 1 || got[0] != "room fault" {
		t.Fatalf("a rooms-only role's queue = %v, want the room's own alarm alone", got)
	}
	if got := messages(devices); len(got) != 1 || got[0] != "device fault" {
		t.Fatalf("a devices-only role's queue = %v, want the device's alarm alone", got)
	}
	if got := messages(f.owner); len(got) != 2 {
		t.Fatalf("the owner's queue = %v, want both", got)
	}
}
