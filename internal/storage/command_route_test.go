package storage_test

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A command sent through a managing component (#3633): a UCC platform read by
// one outpost reboots a codec read by another, or sets its volume.

// uccSpec is a platform that reboots a device it lists and sets its volume,
// each named by its record. The volume command takes its value in its own
// param, and the platform reports each device's volume.
const uccSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "DEVICES"},
		"emits": [{"name": "volume", "extract": {"regex": "^VOL (\\S+)$"}}]}],
	"commands": [
		{"command_type": "rig-reboot", "request": {"line": "REBOOT ${arg.record} ${arg.mode}"}},
		{"command_type": "rig-set-volume", "request": {"line": "VOL ${arg.record} ${arg.level}"}},
		{"command_type": "set-device-mute", "request": {"line": "MUTE ${arg.record} ${value}"}, "settle": {"from": "response", "extract": {"regex": "^MUTED (\\S+)$"}}}],
	"provides": [{"type": "manages", "instances": "records", "for": "component",
		"operations": {"reboot": {"command": "rig-reboot", "record": "$instance", "mode": "soft"}},
		"declared_value_writes": {"volume": {"command": "rig-set-volume", "record": "$instance"}, "mute": {"command": "set-device-mute", "record": "$instance"}},
		"record_key": {"key": "ucc-room-id", "unique": true}}]}`

// codecSpec is a codec with no command of its own; rebootingCodecSpec has its
// own reboot.
const codecSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"}, "emits": [{"name": "volume", "extract": {"regex": "^VOL (\\S+)$"}}]}]}`

var rebootingCodecSpec = strings.Replace(codecSpec, `"polls":`, `"commands": [{"command_type": "reboot", "request": {"line": "REBOOT"}}], "polls":`, 1)

// routeRig is a codec on outpost-b managed by ucc-cloud, on outpost-a, as
// record D-1, which the platform has reported.
type routeRig struct {
	relFixture
	ucc, codec string
	uccEP      string // the platform's endpoint's name
	codecEP    string
	rel        string // the manages relationship
}

func newRouteRig(t *testing.T, codecDriver string) *routeRig {
	t.Helper()
	f := managedFixture(t, "codec-a")
	all := scope.Set{All: true}
	if _, err := f.gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "outpost-b"}, all, all); err != nil {
		t.Fatal(err)
	}
	for _, ct := range []storage.CommandTypeSpec{
		{Name: "rig-reboot", ParamsSchema: []byte(`{"type":"object","required":["record","mode"],"additionalProperties":false,"properties":{"record":{"type":"string"},"mode":{"type":"string"},"reason":{"type":"string"}}}`)},
		{Name: "rig-set-volume", TargetMetricType: "volume", SettleWindowSeconds: 15, ValueParam: "level",
			ParamsSchema: []byte(`{"type":"object","required":["record","level"],"additionalProperties":false,"properties":{"record":{"type":"string"},"level":{"type":"number"}}}`)},
		{Name: "set-device-mute", TargetPropertyType: "mute", SettleWindowSeconds: 15},
	} {
		if _, err := f.gw.CreateCommandType(f.ctx, "", ct); err != nil {
			t.Fatalf("command type %s: %v", ct.Name, err)
		}
	}
	r := &routeRig{relFixture: f, ucc: f.managedBy, codec: f.rooms["codec-a"]}
	r.uccEP = r.attach(t, "ucc-cloud", "outpost-a", "ucc-proto", uccSpec)
	r.codecEP = r.attach(t, "codec-a", "outpost-b", "codec-proto", codecDriver)
	bindOfficialRules(t, f.gw, "generic-device")
	r.rel = r.manage(t, "D-1")
	r.report(t, "D-1")
	return r
}

func (r *routeRig) attach(t *testing.T, component, outpost, name, spec string) string {
	t.Helper()
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatalf("create driver %s: %v", name, err)
	}
	e, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &component, Outpost: &outpost, Inputs: map[string]string{"host": "10.20.9.60"}}, scope.Set{All: true})
	if err != nil {
		t.Fatalf("attach %s to %s: %v", name, component, err)
	}
	return e.Name
}

func (r *routeRig) manage(t *testing.T, record string) string {
	t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, r.actor, manage("ucc-cloud", record, "codec-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	return rel.ID
}

// read lands one reading an outpost made on an endpoint of component.
func (r *routeRig) read(t *testing.T, component, endpoint, key, value string) {
	t.Helper()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.OutpostWriter(component, endpoint), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: component,
		Key: key, Instance: endpoint, Value: value, Source: endpoint, TS: r.dbNow(t)}}); err != nil {
		t.Fatalf("%s %s = %q: %v", endpoint, key, value, err)
	}
}

func (r *routeRig) dbNow(t *testing.T) time.Time {
	t.Helper()
	var now time.Time
	if err := r.conn.QueryRow(r.ctx, `select clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now.UTC()
}

// report resolves one record of the platform's, as a batch that names it does.
func (r *routeRig) report(t *testing.T, record string) {
	t.Helper()
	if _, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ucc: {{Key: "ucc-room-id", Value: record}}}); err != nil {
		t.Fatal(err)
	}
}

// fanVolume lands a volume the platform reports for the codec.
func (r *routeRig) fanVolume(t *testing.T, v float64) {
	t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(r.ucc), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.codec,
		Key: "volume", Value: v, Source: "ucc-cloud/" + r.uccEP, TS: r.dbNow(t)}}); err != nil {
		t.Fatal(err)
	}
}

func (r *routeRig) issue(commandType, value, params string) (*storage.Command, error) {
	var v, p []byte
	if value != "" {
		v = []byte(value)
	}
	if params != "" {
		p = []byte(params)
	}
	return r.gw.IssueComponentCommand(r.ctx, r.actor, r.codec, commandType, "", v, p, scope.Set{All: true})
}

func (r *routeRig) mustIssue(t *testing.T, commandType, value, params string) *storage.Command {
	t.Helper()
	cmd, err := r.issue(commandType, value, params)
	if err != nil {
		t.Fatalf("issue %s: %v", commandType, err)
	}
	return cmd
}

func (r *routeRig) pull(t *testing.T, outpost string) []storage.CommandDelivery {
	t.Helper()
	got, err := r.gw.PendingOutpostCommands(r.ctx, outpost)
	if err != nil {
		t.Fatalf("pull for %s: %v", outpost, err)
	}
	return got
}

func (r *routeRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (r *routeRig) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *routeRig) command(t *testing.T, id int64) *storage.CommandRecord {
	t.Helper()
	rec, err := r.gw.GetComponentCommand(r.ctx, r.codec, id)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// redeliverable makes a delivered command due again, as its outpost's silence does.
func (r *routeRig) redeliverable(t *testing.T, id int64) {
	t.Helper()
	r.exec(t, `update command set dispatched_at = dispatched_at - interval '1 minute' where id = $1`, id)
}

// A reboot sent to a codec that has no reboot of its own goes through the
// platform that manages it: the platform's outpost alone pulls it, as the
// platform's own command for the codec's record, and the row, its events and
// its outcome are the codec's (#3633).
func TestARebootGoesThroughTheManagingPlatform(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	cmd := r.mustIssue(t, "reboot", "", `{"reason": "hung"}`)
	var got string
	if err := r.conn.QueryRow(r.ctx, `select relationship_type || ' ' || (relationship_id = $2::uuid) || ' ' || target_kind || ' ' || (target_id = component_id) || ' ' || (via_component_id = $3::uuid)
		|| ' ' || (target_instance is null) || ' ' || (component_id = $4::uuid) from command where id = $1`, cmd.ID, r.rel, r.ucc, r.codec).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "manages true component true true true true" {
		t.Errorf("the command row = %s", got)
	}
	if rec := r.command(t, cmd.ID); rec.CommandType != "reboot" || rec.Via != "ucc-cloud" || rec.Endpoint != r.uccEP || rec.Outpost != "outpost-a" || rec.Driver != "ucc-proto" || rec.Phase != storage.PhaseQueued {
		t.Errorf("the queued command = %+v", rec)
	}
	if d := r.pull(t, "outpost-b"); len(d) != 0 {
		t.Fatalf("the codec's own outpost pulled %+v, want nothing", d)
	}
	d := r.pull(t, "outpost-a")
	if len(d) != 1 || d[0].ID != cmd.ID || d[0].Line != "REBOOT D-1 soft" || !d[0].Disruptive {
		t.Fatalf("the platform's outpost pulled %+v", d)
	}
	if again := r.pull(t, "outpost-a"); len(again) != 0 {
		t.Errorf("a second pull delivered it again: %+v", again)
	}
	if err := r.gw.RecordCommandExecution(r.ctx, "outpost-b", cmd.ID, "", "OK"); !errors.Is(err, storage.ErrCommandNotDispatchedHere) {
		t.Errorf("a report from the codec's outpost = %v, want refused", err)
	}
	if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "", "OK"); err != nil {
		t.Fatal(err)
	}
	if rec := r.command(t, cmd.ID); rec.Status != "settled" {
		t.Errorf("after its report = %+v", rec)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.codec); n != 2 {
		t.Errorf("the codec's timeline holds %d command events, want issued and settled", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.ucc); n != 0 {
		t.Errorf("the platform's timeline holds %d command events, want none", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and attributes::text like '%D-1%'`, r.codec); n != 0 {
		t.Error("the codec's timeline names the platform's record")
	}
	if n := r.count(t, `select count(*) from audit_log where resource = 'command' and resource_id = $1::bigint::text and new->>'via' = $2`, cmd.ID, r.ucc); n != 1 {
		t.Errorf("%d audit rows name the platform, want 1", n)
	}
}

// While the codec's own polls are up its own reboot is sent; once they are
// down the platform's is; and with no platform, its own again.
func TestTheComponentsOwnCommandWinsWhileItsPollsAreUp(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, rebootingCodecSpec)
	via := func(cmd *storage.Command) string { return r.command(t, cmd.ID).Via }
	r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
	own := r.mustIssue(t, "reboot", "", "")
	if v := via(own); v != "" {
		t.Errorf("while the codec is up the reboot went through %q", v)
	}
	if d := r.pull(t, "outpost-b"); len(d) != 1 || d[0].Line != "REBOOT" {
		t.Errorf("the codec's outpost pulled %+v", d)
	}
	r.read(t, r.codec, r.codecEP, "endpoint-reachable", "down")
	if v := via(r.mustIssue(t, "reboot", "", "")); v != "ucc-cloud" {
		t.Errorf("while the codec is down the reboot went through %q, want the platform", v)
	}
	if d := r.pull(t, "outpost-b"); len(d) != 0 {
		t.Errorf("the codec's outpost pulled the platform's command: %+v", d)
	}
	if err := r.gw.EndRelationship(r.ctx, r.actor, r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if v := via(r.mustIssue(t, "reboot", "", "")); v != "" {
		t.Errorf("with no platform the reboot went through %q", v)
	}
}

// A refusal names the platform by its name and says nothing else of it: not
// its endpoint, nor the record it knows the codec by, since the caller may not
// be able to read it (#3889). No refusal records anything.
func TestARefusalNamesTheManagerAndNothingElse(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	refused := func(state string) {
		t.Helper()
		_, err := r.issue("reboot", "", "")
		var no *storage.CommandRouteRefusal
		if !errors.As(err, &no) || !strings.HasPrefix(no.Reason, "ucc-cloud ") {
			t.Fatalf("issue %s = %v, want refused naming the platform", state, err)
		}
		for _, hidden := range []string{"D-1", r.uccEP, r.ucc, r.rel, "outpost-a"} {
			if strings.Contains(no.Reason, hidden) {
				t.Errorf("issue %s is told %q, which holds %q", state, no.Reason, hidden)
			}
		}
	}
	r.exec(t, `insert into alarm (component_id, severity, message, dedup_key) values ($1, (select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.ucc)
	refused("while it is out")
	r.exec(t, `update alarm set cleared_at = now() where component_id = $1`, r.ucc)
	r.read(t, r.ucc, r.uccEP, "endpoint-reachable", "down")
	refused("while it is not answering")
	r.read(t, r.ucc, r.uccEP, "endpoint-reachable", "up")
	r.exec(t, `delete from manages_relationship_live where relationship_id = $1`, r.rel)
	refused("before it reported the record")
	if n := r.count(t, `select count(*) from command where component_id = $1`, r.codec); n != 0 {
		t.Errorf("refusals recorded %d commands", n)
	}
}

// What the platform cannot pass on now is refused with the reason: it has an
// open outage alarm, its endpoint is down, or it has never reported the
// record.
func TestARoutedCommandIsRefusedWhileTheManagerCannotPassItOn(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	refused := func(want string) {
		t.Helper()
		_, err := r.issue("reboot", "", "")
		var no *storage.CommandRouteRefusal
		if !errors.As(err, &no) || !strings.Contains(no.Reason, want) {
			t.Errorf("issue = %v, want refused with %q", err, want)
		}
	}
	r.exec(t, `insert into alarm (component_id, severity, message, dedup_key) values ($1, (select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.ucc)
	refused("open outage alarm")
	r.exec(t, `update alarm set cleared_at = now() where component_id = $1`, r.ucc)
	r.read(t, r.ucc, r.uccEP, "endpoint-reachable", "down")
	refused("not answering")
	r.read(t, r.ucc, r.uccEP, "endpoint-reachable", "up")

	// The record's own state, as the manages row says it.
	r.exec(t, `delete from manages_relationship_live where relationship_id = $1`, r.rel)
	refused("never reported")
	r.report(t, "D-1")
	r.mustIssue(t, "reboot", "", "")
}

// A record its platform has stopped listing is missing, and a command through
// the platform for it still goes: the platform may well still manage it, and a
// missing record is the one an operator most wants to reboot. One never
// reported is refused with the reason (#3633).
func TestARoutedCommandStillGoesForARecordThePlatformDoesNotList(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	refused := func(want string) {
		t.Helper()
		_, err := r.issue("reboot", "", "")
		var no *storage.CommandRouteRefusal
		if !errors.As(err, &no) || !strings.Contains(no.Reason, want) {
			t.Errorf("issue = %v, want refused with %q", err, want)
		}
	}
	r.exec(t, `update manages_relationship_live set missing_since = now() where relationship_id = $1`, r.rel)
	cmd := r.mustIssue(t, "reboot", "", "")
	if d := r.pull(t, "outpost-a"); len(d) != 1 || d[0].ID != cmd.ID {
		t.Errorf("the platform's outpost pulled %+v, want the reboot", d)
	}
	r.exec(t, `delete from manages_relationship_live where relationship_id = $1`, r.rel)
	refused("never reported")
}

// Params the platform's own command refuses are refused at the door, and so is
// one that would name another record.
func TestARoutedCommandsParamsAreHeldToWhatTheManagerSends(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	for params, want := range map[string]string{
		`{"record": "D-2"}`: `"record" is set by the component that manages this one`,
		`{"speed": 3}`:      "speed",
	} {
		if _, err := r.issue("reboot", "", params); !errors.Is(err, storage.ErrCommandParamsInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("params %s = %v, want refused naming %q", params, err, want)
		}
	}
	if n := r.count(t, `select count(*) from command`); n != 0 {
		t.Errorf("%d commands recorded", n)
	}
}

// Two servers and two pulls at once deliver a routed command once, and a
// redelivery adds no hold.
func TestARoutedCommandIsDeliveredAndHeldOnce(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	const n = 10
	want := map[int64]bool{}
	for range n {
		want[r.mustIssue(t, "reboot", "", "").ID] = true
	}
	var mu sync.Mutex
	got := map[int64]int{}
	var wg sync.WaitGroup
	for i := range 8 {
		gw := []*storage.PG{r.gw, other}[i%2]
		outpost := []string{"outpost-a", "outpost-a", "outpost-b"}[i%3]
		wg.Add(1)
		go func() {
			defer wg.Done()
			ds, err := gw.PendingOutpostCommands(r.ctx, outpost)
			if err != nil {
				t.Errorf("pull: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, d := range ds {
				got[d.ID]++
				if outpost != "outpost-a" {
					t.Errorf("outpost-b pulled command %d", d.ID)
				}
			}
		}()
	}
	wg.Wait()
	for id := range want {
		if got[id] != 1 {
			t.Errorf("command %d delivered %d times, want once", id, got[id])
		}
	}
	holds := `select count(*) from command_hold where component_id = $1 and downstream_instance is null and ended_at is null`
	if h := r.count(t, holds, r.codec); h != n {
		t.Errorf("%d holds, want one per command", h)
	}
	for id := range want {
		r.redeliverable(t, id)
	}
	if ds := r.pull(t, "outpost-a"); len(ds) != n {
		t.Errorf("%d redelivered, want %d", len(ds), n)
	}
	if h := r.count(t, holds, r.codec); h != n {
		t.Errorf("%d holds after the redelivery, want %d", h, n)
	}
}

// A managed reboot holds the codec's reachability alarm, which another outpost
// reads, from its delivery until the codec is back, or for the command's hold
// at most. A refusal is never held.
func TestAManagedRebootHoldsTheAlarmReadOnAnotherOutpost(t *testing.T) {
	t.Parallel()
	alarmed := func(t *testing.T, r *routeRig) bool {
		return r.count(t, `select count(*) from alarm where component_id = $1 and dedup_key like '%:' || $2`, r.codec, r.codecEP) > 0
	}
	sweep := func(t *testing.T, r *routeRig, after time.Duration) {
		t.Helper()
		if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	reboot := func(t *testing.T, deliver bool) *routeRig {
		r := newRouteRig(t, codecSpec)
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
		cmd := r.mustIssue(t, "reboot", "", "")
		if deliver {
			if d := r.pull(t, "outpost-a"); len(d) != 1 || len(d[0].HoldEndpoints) != 0 {
				t.Fatalf("pulled %+v, want the reboot with no gate of its own to close", d)
			}
			if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "down")
		return r
	}
	ended := `select count(*) from command_hold where component_id = $1 and ended_at is not null`

	t.Run("until it is back", func(t *testing.T) {
		t.Parallel()
		r := reboot(t, true)
		for _, after := range []time.Duration{30 * time.Second, 2 * time.Minute, 4 * time.Minute} {
			if sweep(t, r, after); alarmed(t, r) {
				t.Fatalf("%v into the reboot: want no alarm", after)
			}
		}
		if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
			t.Fatal(err)
		}
		if n := r.count(t, ended, r.codec); n != 0 {
			t.Fatal("the hold ended while the codec is down")
		}
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "down")
		if sweep(t, r, 4*time.Minute); !alarmed(t, r) {
			t.Error("a second outage after the codec came back is held by the reboot")
		}
	})
	t.Run("ends when it is back", func(t *testing.T) {
		t.Parallel()
		r := reboot(t, true)
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
		if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
			t.Fatal(err)
		}
		if n := r.count(t, ended, r.codec); n != 1 {
			t.Errorf("%d ended holds once the codec is back, want 1", n)
		}
	})
	t.Run("for its hold at most", func(t *testing.T) {
		t.Parallel()
		r := reboot(t, true)
		if sweep(t, r, 6*time.Minute); !alarmed(t, r) {
			t.Error("a codec that never came back raised no alarm past the hold")
		}
		r.exec(t, `update command set dispatched_at = dispatched_at - interval '6 minutes'`)
		if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
			t.Fatal(err)
		}
		if n := r.count(t, ended, r.codec); n != 1 {
			t.Errorf("%d ended holds past the hold, want 1", n)
		}
	})
	t.Run("not once the platform refused it", func(t *testing.T) {
		t.Parallel()
		r := newRouteRig(t, codecSpec)
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
		cmd := r.mustIssue(t, "reboot", "", "")
		if d := r.pull(t, "outpost-a"); len(d) != 1 {
			t.Fatalf("pulled %+v, want the reboot", d)
		}
		if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "http status 403", `{"error": "not allowed"}`); err != nil {
			t.Fatal(err)
		}
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "down")
		if sweep(t, r, 4*time.Minute); !alarmed(t, r) {
			t.Error("a reboot the platform refused holds the alarm of a codec that then went down")
		}
		if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
			t.Fatal(err)
		}
		if n := r.count(t, ended, r.codec); n != 1 {
			t.Errorf("%d ended holds after the refusal, want 1", n)
		}
	})
	t.Run("still when no answer came back", func(t *testing.T) {
		t.Parallel()
		r := newRouteRig(t, codecSpec)
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "up")
		cmd := r.mustIssue(t, "reboot", "", "")
		r.pull(t, "outpost-a")
		// The platform may have passed the reboot on before the answer was lost.
		if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "timed out waiting for the answer", ""); err != nil {
			t.Fatal(err)
		}
		r.read(t, r.codec, r.codecEP, "endpoint-reachable", "down")
		if sweep(t, r, 4*time.Minute); alarmed(t, r) {
			t.Error("a reboot whose answer was lost raised an alarm inside its hold")
		}
	})
	t.Run("not before delivery", func(t *testing.T) {
		t.Parallel()
		r := reboot(t, false)
		if sweep(t, r, 4*time.Minute); !alarmed(t, r) {
			t.Error("a reboot still in the queue holds the alarm")
		}
	})
	t.Run("not a refusal", func(t *testing.T) {
		t.Parallel()
		r := reboot(t, true)
		r.read(t, r.codec, r.codecEP, "endpoint-rejection", "authenticated auth fp-1")
		if sweep(t, r, 4*time.Minute); !alarmed(t, r) {
			t.Error("a refusal is held by the reboot")
		}
	})
}

// A key only a manages relationship uses is in use: its delete is refused
// with the count, live or ended.
func TestAManagesRecordKeyInUseIsNotDeleted(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	if _, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "amp-channel", DataType: "string", Label: "Amp channel"}); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `update manages_relationship set key_id = (select id from property_type where name = 'amp-channel')`)
	refused := func(when string) {
		t.Helper()
		var inUse *storage.RecordKeyInUseError
		if err := r.gw.DeletePropertyType(r.ctx, "", "amp-channel"); !errors.As(err, &inUse) || inUse.Relationships != 1 {
			t.Fatalf("delete the key %s = %v, want RecordKeyInUseError counting 1", when, err)
		}
	}
	refused("of a live manages relationship")
	r.exec(t, `update manages_relationship set ended_at = now()`)
	refused("once it has ended")
}

// A volume sent through the platform is confirmed by the volume the codec's
// own endpoint reads, or the platform reports for it, and by nothing else.
func TestAManagedValueIsConfirmedByItsReadBack(t *testing.T) {
	t.Parallel()
	volume := func(t *testing.T, r *routeRig, ep string, v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.OutpostWriter(r.codec, ep), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.codec, Key: "volume", Value: v, Source: ep, TS: r.dbNow(t)}}); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		read   func(*testing.T, *routeRig)
		status string
	}{
		"by the codec's own endpoint": {func(t *testing.T, r *routeRig) { volume(t, r, r.codecEP, 0.4) }, "settled"},
		"by the platform":             {func(t *testing.T, r *routeRig) { r.fanVolume(t, 0.4) }, "settled"},
		"another value":               {func(t *testing.T, r *routeRig) { volume(t, r, r.codecEP, 0.7) }, "failed"},
		"by nothing":                  {func(*testing.T, *routeRig) {}, "timed-out"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRouteRig(t, codecSpec)
			if name != "by nothing" {
				r.fanVolume(t, 0.2)
			}
			cmd := r.mustIssue(t, "set-volume", "0.4", "")
			if rec := r.command(t, cmd.ID); rec.Via != "ucc-cloud" || string(rec.Intended) != "0.4" || rec.Target != "volume" {
				t.Fatalf("the command = %+v", rec)
			}
			if d := r.pull(t, "outpost-b"); len(d) != 0 {
				t.Errorf("the codec's outpost pulled %+v", d)
			}
			d := r.pull(t, "outpost-a")
			if len(d) != 1 || d[0].Line != "VOL D-1 0.4" || d[0].Disruptive || len(d[0].Watch) != 1 {
				t.Fatalf("the platform's outpost pulled %+v, want the volume with the platform's poll watched", d)
			}
			if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "", "OK"); err != nil {
				t.Fatal(err)
			}
			c.read(t, r)
			r.exec(t, `update command set ts = ts - interval '1 minute' where id = $1`, cmd.ID)
			r.exec(t, `update metric_declared set ts = ts - interval '1 minute' where command_id = $1`, cmd.ID)
			if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
				t.Fatal(err)
			}
			if rec := r.command(t, cmd.ID); rec.Status != c.status {
				t.Errorf("%s: %s (%s), want %s", name, rec.Status, rec.Reason, c.status)
			}
		})
	}
}

// The platform's reply settles a command its driver settles from the response,
// as the platform's report of the codec.
func TestAManagersReplySettlesACommand(t *testing.T) {
	t.Parallel()
	for reply, want := range map[string]string{"MUTED true": "settled", "MUTED false": "failed", "ERR": "failed"} {
		r := newRouteRig(t, codecSpec)
		cmd := r.mustIssue(t, "set-mute", `"true"`, "")
		if d := r.pull(t, "outpost-a"); len(d) != 1 || d[0].Line != "MUTE D-1 true" {
			t.Fatalf("pulled %+v", d)
		}
		if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "", reply); err != nil {
			t.Fatal(err)
		}
		rec := r.command(t, cmd.ID)
		if rec.Status != want || rec.SettleMode != storage.SettleModeReply || rec.SettledBy != storage.SettledByReply {
			t.Errorf("reply %q: %s by %s (%s), want %s", reply, rec.Status, rec.SettledBy, rec.Reason, want)
		}
		if reply == "ERR" {
			continue
		}
		if n := r.count(t, `select count(*) from property where component_id = $1 and provenance = 'observed' and source = 'ucc-cloud/' || $2 and upstream_component_id = $3
			and property_type_id = (select id from property_type where name = 'mute')`, r.codec, r.uccEP, r.ucc); n != 1 {
			t.Errorf("reply %q wrote %d mute readings as the platform's", reply, n)
		}
	}
}

// A relationship a command still in flight was sent through cannot be purged,
// and the refusal names the command. Ended before the outpost took it, the
// command is sent by nobody and times out saying so.
func TestARelationshipInUseIsNotPurged(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	cmd := r.mustIssue(t, "reboot", "", "")
	if err := r.gw.EndRelationship(r.ctx, r.actor, r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	var inUse *storage.RelationshipInUseError
	if err := r.gw.PurgeRelationship(r.ctx, r.actor, r.rel, allRelScopes()); !errors.As(err, &inUse) || len(inUse.Commands) != 1 || !strings.Contains(inUse.Commands[0], "reboot") {
		t.Fatalf("purge = %v, want refused naming the reboot", err)
	}
	for _, o := range []string{"outpost-a", "outpost-b"} {
		if d := r.pull(t, o); len(d) != 0 {
			t.Errorf("%s pulled %+v after the relationship ended", o, d)
		}
	}
	r.exec(t, `update command set ts = ts - interval '11 minutes' where id = $1`, cmd.ID)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if rec := r.command(t, cmd.ID); rec.Status != "timed-out" || !strings.Contains(rec.Reason, "the relationship ended") {
		t.Errorf("the stranded command = %s (%s)", rec.Status, rec.Reason)
	}
	if err := r.gw.PurgeRelationship(r.ctx, r.actor, r.rel, allRelScopes()); err != nil {
		t.Errorf("purge once it timed out: %v", err)
	}
}

// Deleting the platform keeps the codec's command and its history.
func TestADeletedManagerLeavesTheCommand(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	cmd := r.mustIssue(t, "set-volume", "0.4", "")
	r.pull(t, "outpost-a")
	r.exec(t, `delete from endpoint where component = $1`, r.ucc)
	all := scope.Set{All: true}
	if err := r.gw.DeleteComponent(r.ctx, r.actor, "ucc-cloud", all, all); err != nil {
		t.Fatal(err)
	}
	rec := r.command(t, cmd.ID)
	if rec.Via != "" || rec.RelationshipID != r.rel || string(rec.Intended) != "0.4" {
		t.Errorf("the command after its platform went = %+v", rec)
	}
	if h := r.relHistory(t, r.rel); !slices.Contains(h, "manages:deleted:ucc-cloud:codec-a") {
		t.Errorf("the relationship's history = %v", h)
	}
}

// A manages relationship a match made hands nobody a command (#3760): one
// sent through it takes command:issue on the component it is for, and
// command:issue on the platform alone commands none of the components it
// manages (#3889). While the link stands only on a value a person typed on the
// component, whoever may edit the component could have typed it to point the
// platform at someone else's device, so the command also needs command:issue
// on the platform. A push of the value is no better: whoever may push to the
// component could send it. Once the component's own outpost reads that value
// from its endpoint, the link stands on its own word and its grant alone
// sends the command, as through a relationship made by hand.
func TestAMatchGivesNobodyACommand(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	all := scope.Set{All: true}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.gw.EndRelationship(r.ctx, r.actor, r.rel, allRelScopes()))
	// A link a person ended is never made again by a match; this test wants
	// the match to make it, so it forgets that one was ended.
	r.exec(t, `delete from match_ended`)
	name := "ucc-matching"
	spec := strings.Replace(uccSpec, `"record_key": {"key": "ucc-room-id", "unique": true}}]}`,
		`"record_key": {"key": "ucc-room-id", "unique": true}, "match": ["record[\"ucc-room-id\"] == component[\"ucc-room-id\"]"]}]}`, 1)
	_, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)})
	must(err)
	_, err = r.gw.CreateProduct(r.ctx, "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"})
	must(err)
	_, err = r.gw.UpdateComponent(r.ctx, "", r.ucc, storage.ComponentPatch{ProductName: &name, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}}, all, all)
	must(err)
	_, err = r.gw.SetProperty(r.ctx, r.actor, "component", r.codec, "ucc-room-id", "", []byte(`"D-1"`), all, all)
	must(err)
	now := time.Now()
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "records", Writer: storage.PushWriter(),
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: r.ucc, Key: "ucc-room-id", Value: "D-1", Count: 1, FirstAt: now, LastAt: now}},
		Records:   []storage.ServiceRecordWrite{{ServiceID: r.ucc, Key: "ucc-room-id", Value: "D-1", Fields: map[string]string{"ucc-room-id": "D-1"}}}})
	must(err)
	_, err = r.gw.MatchRecords(r.ctx)
	must(err)
	if n := r.count(t, `select count(*) from manages_relationship where by = 'match' and ended_at is null and downstream_component_id = $1`, r.codec); n != 1 {
		t.Fatalf("the match made %d manages relationships, want one", n)
	}
	r.report(t, "D-1")
	for who, issue := range map[string]scope.Set{"the platform alone": {IDs: []string{r.ucc}}, "neither": {}} {
		// The issue route's check is on the component it is for.
		if _, err := r.gw.ResolveActionTarget(r.ctx, "component", r.codec, all, issue); !errors.Is(err, storage.ErrComponentForbidden) {
			t.Errorf("a caller with command:issue on %s = %v, want forbidden", who, err)
		}
	}
	codecOnly := scope.Set{IDs: []string{r.codec}}
	id, err := r.gw.ResolveActionTarget(r.ctx, "component", r.codec, all, codecOnly)
	must(err)

	// The link stands on a typed value: the codec alone is not enough.
	_, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly)
	var refused *storage.CommandRouteRefusal
	if !errors.As(err, &refused) || !refused.Forbidden || !strings.Contains(refused.Reason, "ucc-cloud manages this component only because of a value someone typed or pushed") {
		t.Fatalf("with the codec alone over a typed value = %v, want a forbidden refusal naming the platform", err)
	}
	if strings.Contains(refused.Reason, "D-1") || strings.Contains(refused.Reason, r.uccEP) {
		t.Errorf("the refusal tells more than the platform's name: %s", refused.Reason)
	}
	if n := r.count(t, `select count(*) from command where component_id = $1`, r.codec); n != 0 {
		t.Errorf("a refused reboot left %d commands", n)
	}
	cmd, err := r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, scope.Set{IDs: []string{r.codec, r.ucc}})
	must(err)
	if v := r.command(t, cmd.ID).Via; v != "ucc-cloud" {
		t.Errorf("with the codec and the platform the reboot went through %q, want the platform", v)
	}

	// The value is pushed as the codec's reading: still not its own word.
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pushed", Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-1", TS: r.dbNow(t)}}})
	must(err)
	_, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly)
	if !errors.As(err, &refused) || !refused.Forbidden {
		t.Errorf("with the codec alone over a pushed value = %v, want a forbidden refusal", err)
	}

	// The codec's own outpost reads the value from its endpoint: the codec
	// alone sends it.
	outpostReads := func() {
		t.Helper()
		_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "read-" + strconv.FormatInt(r.dbNow(t).UnixNano(), 10), Writer: storage.OutpostWriter(r.codec, r.codecEP),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-1", Source: r.codecEP, TS: r.dbNow(t)}}})
		must(err)
	}
	outpostReads()
	cmd, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly)
	must(err)
	if v := r.command(t, cmd.ID).Via; v != "ucc-cloud" {
		t.Errorf("with the codec alone the reboot went through %q, want the platform", v)
	}

	// A push of the same value lands no new row, and leaves the reading the
	// outpost's. A push of another value and then of this one again leaves a
	// pushed value, not the codec's own word, until the outpost reads it again.
	for i, v := range []string{"D-1", "D-2", "D-1"} {
		_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pushed-" + strconv.Itoa(i), Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{
			{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: v, TS: r.dbNow(t)}}})
		must(err)
		_, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly)
		if i == 0 && err != nil {
			t.Errorf("with the codec alone after a push of the value it read = %v, want it sent", err)
		}
		if i == 2 && (!errors.As(err, &refused) || !refused.Forbidden) {
			t.Errorf("with the codec alone after the value was pushed back = %v, want a forbidden refusal", err)
		}
	}
	// The outpost reads D-1 again. Its own series already says D-1, so no row
	// lands, but the reading is still the codec's word now.
	outpostReads()
	if _, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly); err != nil {
		t.Errorf("with the codec alone once the outpost reads the value again = %v, want it sent", err)
	}

	// A push dated a year ahead holds the field only until the outpost's next
	// reading: the outpost's own series already says D-1, so no row lands, but
	// the reading replaces the pushed value whatever its date.
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pushed-ahead", Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-9", TS: r.dbNow(t).AddDate(1, 0, 0)}}})
	must(err)
	if _, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly); !errors.As(err, &refused) || !refused.Forbidden {
		t.Errorf("with the codec alone over a value pushed a year ahead = %v, want a forbidden refusal", err)
	}
	outpostReads()
	if _, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly); err != nil {
		t.Errorf("with the codec alone once the outpost reads over a value pushed a year ahead = %v, want it sent", err)
	}

	// A reading the outpost made before a push, landing after it, does not
	// replace the pushed value: it is not what the codec says now. Its next
	// reading does.
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pushed-now", Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-4", TS: r.dbNow(t)}}})
	must(err)
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "read-late", Writer: storage.OutpostWriter(r.codec, r.codecEP),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-1", Source: r.codecEP, TS: r.dbNow(t).Add(-time.Hour)}}})
	must(err)
	if _, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly); !errors.As(err, &refused) || !refused.Forbidden {
		t.Errorf("with the codec alone after a reading older than the push = %v, want a forbidden refusal", err)
	}
	outpostReads()
	if _, err = r.gw.IssueComponentCommand(r.ctx, r.actor, id, "reboot", "", nil, nil, codecOnly); err != nil {
		t.Errorf("with the codec alone once the outpost reads after the push = %v, want it sent", err)
	}

	// The second read of a newly compared field finds a newer pushed value
	// than the one the outpost marked (a push that landed while the driver
	// was saved, so no match_value row kept it): the value it writes is not
	// the outpost's, so it is not polled.
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pushed-while-saved", Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: r.codec, Key: "ucc-room-id", Value: "D-3", TS: r.dbNow(t).AddDate(2, 0, 0)}}})
	must(err)
	r.exec(t, `update match_value set value = 'D-1', polled = true, seen_ts = now() where component_id = $1`, r.codec)
	r.exec(t, `update match_key set refilled = false, added_at = now() - interval '1 minute'`)
	_, err = r.gw.MatchRecords(r.ctx)
	must(err)
	if n := r.count(t, `select count(*) from match_value where component_id = $1 and value = 'D-3' and not polled`, r.codec); n != 1 {
		t.Errorf("the refill left %d unpolled D-3 values, want the pushed value it read kept as pushed", n)
	}
}
