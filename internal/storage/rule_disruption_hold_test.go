package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A planned disruption holds the reachability alarm while its device boots
// (#2927). A reboot (or an outlet cut) closes the gates of the endpoints it
// takes down with a disrupted reason, which the outpost publishes as the
// endpoint's endpoint-rejection, and holds it until the endpoint's own first
// up reading or the command type's hold backstop. While the published gate
// holds it, a rule on the endpoint's endpoint-reachable does not fire,
// however long the boot; its streak waits. What it must not hold back: the
// backstop passing with the device still down, a refusal (the device answered
// and refused, which no boot explains), and every endpoint whose own gate
// holds no disruption.

// disruptionRig is a component with two endpoints on one outpost, a reboot
// issued and delivered against it.
type disruptionRig struct {
	ctx           context.Context
	gw            *storage.PG
	conn          *pgx.Conn
	comp, outpost string
	tcp, icmp     string // the endpoints' names
	command       int64
	delivered     time.Time
}

func newDisruptionRig(t *testing.T) *disruptionRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-9"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	// The shipped rules bind to the product its components share (#3252).
	bindOfficialRules(t, gw, "generic-device")
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-9"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "reboot-proto", Label: "Reboot Proto", Version: "1.0.0", Spec: []byte(rebootProtoSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	name, drv, node := "codec-9", "reboot-proto", "edge-9"
	tcp, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &name, Outpost: &node, Choice: storage.AnyOutpost, Inputs: map[string]string{"host": "10.20.9.60"}}, all)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	icmp, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &name, Outpost: &node, Choice: storage.AnyOutpost, Params: []byte(`{"target":"10.20.9.61"}`)}, all)
	if err != nil {
		t.Fatalf("create icmp endpoint: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	r := &disruptionRig{ctx: ctx, gw: gw, conn: conn, comp: comp.ID, tcp: tcp.Name, icmp: icmp.Name}
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select user_id::text from outpost where name = 'edge-9'`).Scan(&r.outpost); err != nil {
		t.Fatal(err)
	}
	cmd, err := gw.IssueCommand(ctx, actor, "component", name, "reboot", "", nil, nil)
	if err != nil {
		t.Fatalf("issue reboot: %v", err)
	}
	if _, err := gw.PendingOutpostCommands(ctx, node); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	r.command = cmd.ID
	if err := conn.QueryRow(ctx, `select dispatched_at from command where id = $1`, cmd.ID).Scan(&r.delivered); err != nil {
		t.Fatalf("the reboot's delivery: %v", err)
	}
	return r
}

// observe lands what the outpost publishes for one endpoint: a property
// sample of key on it.
func (r *disruptionRig) observe(t *testing.T, endpoint, key, value string) {
	t.Helper()
	w := storage.OutpostWriter(r.comp, endpoint)
	w.Outpost = r.outpost
	if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp,
		Key: key, Instance: endpoint, Value: value, Source: endpoint, TS: time.Now().UTC()}}); err != nil {
		t.Fatalf("publish %s %s = %q: %v", endpoint, key, value, err)
	}
}

// disrupted is the gate value the outpost publishes for an endpoint the
// reboot holds.
func (r *disruptionRig) disrupted() string {
	return fmt.Sprintf("disrupted %s command-%d", r.delivered.UTC().Format(time.RFC3339), r.command)
}

// sweep runs the rule sweep as the server would after after.
func (r *disruptionRig) sweep(t *testing.T, after time.Duration) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(after)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
}

// alarmed reports whether a reachability-lost alarm was ever raised on the
// endpoint, open or cleared.
func (r *disruptionRig) alarmed(t *testing.T, endpoint string) bool {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
		where a.component_id = $1::uuid and er.name = 'reachability-lost' and a.dedup_key like '%:' || $2`, r.comp, endpoint).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestAPlannedRebootHoldsTheReachabilityAlarmUntilTheDeviceIsBack(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	r.observe(t, r.tcp, "endpoint-reachable", "up")
	r.observe(t, r.tcp, "endpoint-rejection", r.disrupted())
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	for _, after := range []time.Duration{20 * time.Second, time.Minute, 4 * time.Minute} {
		r.sweep(t, after)
		if r.alarmed(t, r.tcp) {
			t.Fatalf("%v into a reboot whose hold stands: want no reachability alarm", after)
		}
	}
	// It boots: the up releases the gate and breaks the streak.
	r.observe(t, r.tcp, "endpoint-reachable", "up")
	r.observe(t, r.tcp, "endpoint-rejection", "none")
	r.sweep(t, 10*time.Minute)
	if r.alarmed(t, r.tcp) {
		t.Fatal("a reboot the device came back from: want no reachability alarm at any point")
	}
}

func TestAPlannedRebootStillAlarmsOnceItsBackstopPasses(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	r.observe(t, r.tcp, "endpoint-rejection", r.disrupted())
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	r.sweep(t, time.Minute)
	if r.alarmed(t, r.tcp) {
		t.Fatal("inside the hold: want no alarm yet")
	}
	// The reboot's hold backstop is 300 s from its delivery. Past it the
	// device that never came back alarms, even with no word from the outpost
	// (a gate still published as disrupted, the outpost gone silent).
	r.sweep(t, time.Until(r.delivered.Add(301*time.Second)))
	if !r.alarmed(t, r.tcp) {
		t.Fatal("past the reboot's 300 s backstop with the device still down: want the reachability alarm")
	}
}

func TestAPlannedRebootStillAlarmsWhenTheOutpostEndsItsHold(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	r.observe(t, r.tcp, "endpoint-rejection", r.disrupted())
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	r.sweep(t, time.Minute)
	if r.alarmed(t, r.tcp) {
		t.Fatal("inside the hold: want no alarm yet")
	}
	// The outpost's own backstop ended the hold (or it restarted, which
	// adopts no disruption): the gate it publishes no longer names it.
	r.observe(t, r.tcp, "endpoint-rejection", fmt.Sprintf("unreachable %s probe-1", time.Now().UTC().Format(time.RFC3339)))
	r.sweep(t, time.Minute)
	if !r.alarmed(t, r.tcp) {
		t.Fatal("the gate no longer disrupted, the device still down: want the reachability alarm")
	}
}

func TestARefusalDuringAPlannedRebootStillAlarms(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	// The device answered and refused the credential: that is no boot.
	r.observe(t, r.tcp, "endpoint-rejection", "authenticated auth fp-1;"+r.disrupted())
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	r.sweep(t, time.Minute)
	if !r.alarmed(t, r.tcp) {
		t.Fatal("a refusal beside the disruption: want the reachability alarm")
	}
}

// A held refusal sends nothing, so its down is a lost ping (ADR-4062), which
// a boot does explain: the planned hold covers it, and the backstop ends it.
func TestAPlannedRebootHoldsAHeldRefusalThatLostItsPing(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	r.observe(t, r.tcp, "endpoint-rejection", "authenticated auth fp-1;"+r.disrupted())
	r.observe(t, r.tcp, "endpoint-responsive-reason", rejection.HeldReason+"auth since 2026-12-26T05:08:19Z, and ping stopped answering at 2026-12-26T05:09:23Z")
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	r.sweep(t, time.Minute)
	if r.alarmed(t, r.tcp) {
		t.Fatal("a refused endpoint gone dark inside its planned reboot alarmed")
	}
	r.sweep(t, time.Hour)
	if !r.alarmed(t, r.tcp) {
		t.Fatal("still dark past the hold: want the reachability alarm")
	}
}

func TestAPlannedRebootHoldsOnlyTheEndpointsItsGateHolds(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	r.observe(t, r.tcp, "endpoint-rejection", r.disrupted())
	r.observe(t, r.tcp, "endpoint-reachable", "down")
	r.observe(t, r.icmp, "endpoint-reachable", "down")
	r.sweep(t, time.Minute)
	if r.alarmed(t, r.tcp) {
		t.Fatal("the held endpoint: want no alarm")
	}
	if !r.alarmed(t, r.icmp) {
		t.Fatal("the endpoint whose gate holds no disruption, down past its sustain: want the reachability alarm")
	}
}

// A planned reboot darkens the switch port its device is plugged into, and
// the shipped port rule's fire on that port is held as the device's own
// reachability is (#2895, seen live on the corporate lab): a port whose every
// dependent is inside a planned disruption's hold raises no Port link down.
// Past the hold, the port still dark alarms.
func TestAPlannedRebootHoldsThePortAlarmOfTheSwitchItIsPluggedInto(t *testing.T) {
	t.Parallel()
	r := newDisruptionRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "sw-9"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "codec-9", storagetest.Link{Upstream: "sw-9", Kind: connection.KindNetworkLink, Port: "ge3"}, all); err != nil {
		t.Fatal(err)
	}
	var sw string
	if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = 'sw-9'`).Scan(&sw); err != nil {
		t.Fatal(err)
	}
	r.observe(t, r.tcp, "endpoint-rejection", r.disrupted())
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: sw,
		Key: storage.PortLinkKey, Instance: "ge3", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	portAlarmed := func() bool {
		t.Helper()
		var n int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
			where a.component_id = $1::uuid and er.name = $2`, sw, storage.PortLinkRule).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	r.sweep(t, time.Minute)
	if portAlarmed() {
		t.Fatal("the port of a device inside its reboot's hold alarmed")
	}
	// The device boots and reads up, its hold ended, before the switch's next
	// walk reads the port up (seen live: a 12 s lag): the port's down is
	// stale, and still held.
	r.observe(t, r.tcp, "endpoint-reachable", "up")
	r.observe(t, r.icmp, "endpoint-reachable", "up")
	r.observe(t, r.tcp, "endpoint-rejection", "none")
	r.sweep(t, time.Minute)
	if portAlarmed() {
		t.Fatal("the port of a device that is back up alarmed on the switch's stale down")
	}
	// A cable pulled under a device reached another way: the port goes down
	// after the device last read up, which explains nothing, so it alarms
	// once its hold has passed.
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: sw,
		Key: storage.PortLinkKey, Instance: "ge3", Value: "up", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: sw,
		Key: storage.PortLinkKey, Instance: "ge3", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.sweep(t, time.Until(r.delivered.Add(301*time.Second)))
	if !portAlarmed() {
		t.Fatal("a port that went down under a device still reading up from before: want the port alarm, not a hold")
	}
}
