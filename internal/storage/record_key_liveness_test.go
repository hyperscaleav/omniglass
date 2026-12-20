package storage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The queries that ask a stored driver spec how a poll reads its records name
// the spec's fields as text, so no compiler sees a renamed field. These tests
// hold them to the spec as it is written today (#3633).

// recordsSpec is an http driver whose one poll reads a list of records, with
// a record key when keyed, and names each row.
func recordsSpec(t *testing.T, keyed bool) []byte {
	t.Helper()
	key := `"row": "input",`
	if keyed {
		key = `"record_key": {"key": "ucc-room-id", "extract": {"jsonpath": "room"}},`
	}
	spec := []byte(fmt.Sprintf(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"path": "/rows"},
			"records": "rows", %s "instance": {"jsonpath": "name"},
			"emits": [{"name": "video-input", "extract": {"jsonpath": "input"}}]}]}`, key))
	var s driver.Spec
	if err := json.Unmarshal(spec, &s); err != nil {
		t.Fatalf("read the spec back: %v", err)
	}
	if p := s.Polls[0]; p.ReadsIdentifiedTable() != keyed || p.ReadsTable() == keyed {
		t.Fatalf("the spec reads an identified table %v and a table %v, want %v and %v", p.ReadsIdentifiedTable(), p.ReadsTable(), keyed, !keyed)
	}
	return spec
}

func (r *livenessRig) setSpec(t *testing.T, spec []byte) {
	t.Helper()
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: spec}); err != nil {
		t.Fatalf("update the driver: %v", err)
	}
}

// A row a service lists under a record key is live while the poll emits its
// key: no complete read is kept for it, so nothing else keeps it.
func TestARowReadUnderARecordKeyStaysLive(t *testing.T) {
	t.Parallel()
	r := newLivenessRig(t)
	r.setSpec(t, recordsSpec(t, true))
	r.observe(t, "mic-1", "hdmi2", time.Second)
	if rec := reconOf(t, r.gw, "component", "panel-1", "video-input"); string(rec.Is) != `"hdmi2"` || rec.IsInstance != "mic-1" {
		t.Fatalf("a row read under a record key: want is=hdmi2 at mic-1; got is=%s at %q", rec.Is, rec.IsInstance)
	}
}

// A command may wait for a complete table read only on a key some driver
// reads as a table, which a poll with a record key is not.
func TestAKeyReadOnlyUnderARecordKeyTakesNoSettleDelay(t *testing.T) {
	t.Parallel()
	r := newLivenessRig(t)
	five := 5
	ct := storage.CommandTypeSpec{Name: "pick-input", TargetPropertyType: "video-input",
		ParamsSchema:  []byte(`{"type": "object", "required": ["port"], "properties": {"port": {"type": "integer"}}}`),
		InstanceParam: "port", IntendedValue: json.RawMessage(`"hdmi1"`), SettleWindowSeconds: 60, SettleAfterSeconds: &five}
	r.setSpec(t, recordsSpec(t, true))
	if _, err := r.gw.CreateCommandType(r.ctx, "", ct); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "no record key") {
		t.Fatalf("a delay on a key read only under a record key = %v, want refused", err)
	}
	r.setSpec(t, recordsSpec(t, false))
	if _, err := r.gw.CreateCommandType(r.ctx, "", ct); err != nil {
		t.Fatalf("a delay on a key read as a table: %v", err)
	}
}
