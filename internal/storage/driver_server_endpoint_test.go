package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// serverDriverSpec is snmpSpec with the collector declared (#3555).
func serverDriverSpec() []byte {
	return []byte(strings.Replace(snmpSpec, `"transport": "snmp",`, `"transport": "snmp", "collector": "server",`, 1))
}

// serverDriverRig is the binding rig plus a driver that declares the server,
// an endpoint attached through it on comp-a1 (under a location bound to
// edge-a), and a plain tcp endpoint beside it.
type serverDriverRig struct {
	*bindingRig
	drv  *storage.Driver
	snmp *storage.Endpoint
}

func newServerDriverRig(t *testing.T) *serverDriverRig {
	t.Helper()
	r := &serverDriverRig{bindingRig: newBindingRig(t)}
	ctx := context.Background()
	all := scope.Set{All: true}
	d, err := r.gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)})
	if err != nil {
		t.Fatal(err)
	}
	r.drv = d
	if _, err := r.gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, true); err != nil {
		t.Fatal(err)
	}
	drv, comp := "snmp-scalar", "comp-a1"
	r.snmp, err = r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
		Inputs: map[string]string{"host": "10.20.4.40", "community": "lab-community"}, SecretRead: all, SecretBind: all, CanAdmin: true}, all)
	if err != nil {
		t.Fatal(err)
	}
	r.bind(t, "location", "room-a1", strptr("edge-a"))
	return r
}

func (r *serverDriverRig) declare(t *testing.T, spec []byte, use storage.SecretUse) error {
	t.Helper()
	_, err := r.gw.UpdateDriver(context.Background(), "", r.drv.ID, storage.DriverPatch{Spec: spec, Use: use})
	return err
}

func (r *serverDriverRig) placement(t *testing.T) *storage.Placement {
	t.Helper()
	ep, err := r.gw.GetEndpoint(context.Background(), r.snmp.ID, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if ep.Placement == nil {
		t.Fatal("the endpoint read carries no placement")
	}
	return ep.Placement
}

func (r *serverDriverRig) heldBy(t *testing.T, who string) bool {
	t.Helper()
	return workEndpoints(t, r.gw, who)[r.snmp.ID]
}

// An endpoint whose driver declares the server is collected by the server
// under a location bound to an outpost, with no pin; its component's other
// endpoint still follows the binding; the read names the driver.
func TestADriverThatDeclaresTheServerIsCollectedByTheServer(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	if !r.heldBy(t, "edge-a") || r.heldBy(t, storage.ServerToken) {
		t.Fatal("before the declaration the driver endpoint follows the location binding to edge-a")
	}
	if err := r.declare(t, serverDriverSpec(), allSecrets); err != nil {
		t.Fatal(err)
	}
	if !r.heldBy(t, storage.ServerToken) || r.heldBy(t, "edge-a") {
		t.Fatal("after the declaration the driver endpoint belongs on the server's worklist only")
	}
	p := r.placement(t)
	if p.Outpost != nil || p.SourceKind != storage.PlacementDriver || p.SourceName != "snmp-scalar" {
		t.Fatalf("placement = %+v, want the server by driver snmp-scalar", p)
	}
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-a"})
	if !workEndpoints(t, r.gw, "edge-a")[r.ep["comp-a1"].ID] {
		t.Fatal("the component's other endpoint left its binding")
	}
}

// A pin on the endpoint still wins over the driver's declaration.
func TestAPinBeatsTheDriversDeclaration(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	if err := r.declare(t, serverDriverSpec(), allSecrets); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := r.gw.UpdateEndpoint(context.Background(), "", r.snmp.ID, storage.EndpointPatch{Outpost: strptr("edge-b"), SecretRead: all, SecretBind: all, CanAdmin: true}, all, all); err != nil {
		t.Fatal(err)
	}
	if p := r.placement(t); p.SourceKind != storage.PlacementPin || p.Outpost == nil || *p.Outpost != "edge-b" {
		t.Fatalf("placement = %+v, want the pin on edge-b", p)
	}
	if !r.heldBy(t, "edge-b") {
		t.Fatal("the pinned endpoint is not on edge-b")
	}
}

// Changing the declaration moves the endpoint, and the move takes the right to
// bind the secret it carries, like any placement move.
func TestChangingTheDeclarationMovesTheEndpointUnderTheSecretGuard(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	noBind := storage.SecretUse{Read: scope.Set{All: true}}
	err := r.declare(t, serverDriverSpec(), noBind)
	if !errors.Is(err, storage.ErrSecretForbidden) {
		t.Fatalf("declaring the server without secret:bind: err = %v, want ErrSecretForbidden", err)
	}
	if !r.heldBy(t, "edge-a") || r.placement(t).SourceKind == storage.PlacementDriver {
		t.Fatal("a refused declaration changed the placement")
	}
	if err := r.declare(t, serverDriverSpec(), allSecrets); err != nil {
		t.Fatal(err)
	}
	// Taking the declaration back moves it again, and is guarded the same.
	if err := r.declare(t, []byte(snmpSpec), noBind); !errors.Is(err, storage.ErrSecretForbidden) {
		t.Fatalf("withdrawing the declaration without secret:bind: err = %v, want ErrSecretForbidden", err)
	}
	if !r.heldBy(t, storage.ServerToken) {
		t.Fatal("a refused withdrawal moved the endpoint")
	}
	if err := r.declare(t, []byte(snmpSpec), allSecrets); err != nil {
		t.Fatal(err)
	}
	if !r.heldBy(t, "edge-a") {
		t.Fatal("the endpoint did not go back to its binding")
	}
}

// Every way of asking agrees: the whole view, a point read, and the order with
// a component binding in the way (the declaration beats it).
func TestADriverDeclarationAgreesAcrossReads(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	ctx := context.Background()
	if err := r.declare(t, serverDriverSpec(), allSecrets); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"location binding", "component binding too"} {
		if state != "location binding" {
			r.bind(t, "component", "comp-a1", strptr("edge-b"))
		}
		var whole, point string
		for q, into := range map[string]*string{
			`select source_kind || ' ' || coalesce(outpost_id::text, '-') from endpoint_placement where endpoint_id = $1`: &whole,
			`select source_kind || ' ' || coalesce(outpost_id::text, '-') from endpoint_placement_for(array[$1::uuid])`:   &point,
		} {
			if err := r.conn.QueryRow(ctx, q, r.snmp.ID).Scan(into); err != nil {
				t.Fatalf("%s: %v", state, err)
			}
		}
		if whole != "driver -" || point != whole {
			t.Fatalf("%s: view = %q, point read = %q, want both %q", state, whole, point, "driver -")
		}
	}
}

// With no binding anywhere, a declaring driver still answers right (the
// function leaves its pin-only fast path for it), and an endpoint attached
// after the declaration is the server's from the start.
func TestADriverDeclarationWorksWithNothingBound(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.unbind(t, "location", "room-a1")
	if err := r.declare(t, serverDriverSpec(), allSecrets); err != nil {
		t.Fatal(err)
	}
	r.bind(t, "platform", "", strptr("edge-b"))
	drv, comp := "snmp-scalar", "comp-b1"
	later, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
		Inputs: map[string]string{"host": "10.20.4.41", "community": "lab-community"}, SecretRead: all, SecretBind: all, CanAdmin: true}, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{r.snmp.ID, later.ID} {
		var kind string
		var outpost *string
		if err := r.conn.QueryRow(ctx, `select source_kind, outpost_id::text from endpoint_placement_for(array[$1::uuid])`, id).Scan(&kind, &outpost); err != nil {
			t.Fatal(err)
		}
		if kind != "driver" || outpost != nil {
			t.Fatalf("endpoint %s: source %q outpost %v, want the driver and the server", id, kind, outpost)
		}
		if !workEndpoints(t, r.gw, storage.ServerToken)[id] || workEndpoints(t, r.gw, "edge-b")[id] {
			t.Fatalf("endpoint %s is not on the server's worklist alone", id)
		}
	}
	// The plain endpoint beside them still follows the platform binding.
	wantCollectors(t, r.collectors(t), map[string]string{"comp-a1": "edge-b"})
}

// A boot write of a driver whose collector flips moves its endpoints and
// writes exactly one audit row naming the driver, the count and the legs.
func TestABootWriteThatMovesEndpointsIsAudited(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	ctx := context.Background()
	count := func() int {
		var n int
		if err := r.conn.QueryRow(ctx, `select count(*) from audit_log where verb = 'move' and resource = 'driver' and resource_id = $1`, r.drv.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	up := func(spec []byte) {
		t.Helper()
		if err := r.gw.UpsertDriver(ctx, storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: spec}); err != nil {
			t.Fatal(err)
		}
	}
	up([]byte(snmpSpec))
	if count() != 0 {
		t.Fatal("a write that moves nothing wrote a move row")
	}
	up(serverDriverSpec())
	if !r.heldBy(t, storage.ServerToken) {
		t.Fatal("the boot write did not move the endpoint to the server")
	}
	if count() != 1 {
		t.Fatalf("move rows = %d, want exactly 1", count())
	}
	var detail string
	if err := r.conn.QueryRow(ctx, `select new::text from audit_log where verb = 'move' and resource = 'driver' and resource_id = $1`, r.drv.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"snmp-scalar"`, `"endpoints_moved": 1`, `"edge-a"`, `"the server"`} {
		if !strings.Contains(detail, want) {
			t.Fatalf("audit detail %s lacks %s", detail, want)
		}
	}
	up(serverDriverSpec())
	if count() != 1 {
		t.Fatal("an unchanged write added a row")
	}
}

// A boot write that leaves a driver's collector alone takes no placement lock
// and reads none of its endpoints' placements (#3555): every driver is
// rewritten on every boot, so a boot that changes nothing must not queue
// behind a placement write once per driver.
func TestAnUnchangedBootWriteTakesNoPlacementLock(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	ctx := context.Background()
	holder, err := r.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('placement/write', 0))`); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// A new version with the same collector: the row changes, the placement does not.
	if err := r.gw.UpsertDriver(wctx, storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.1", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatalf("an upsert that keeps the collector waited on the placement lock: %v", err)
	}
}

// A boot write that read the collector as unchanged must not change it after
// all (#3555). Here another server commits a new collector while this write
// waits on the driver row: the write still lands its own collector, but under
// the placement lock, so the move is announced and audited like any other.
func TestABootWriteRacingACollectorChangeStillTakesTheLock(t *testing.T) {
	t.Parallel()
	r := newServerDriverRig(t)
	ctx := context.Background()
	other, err := r.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	if _, err := other.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('placement/write', 0))`); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, `update driver set spec = $1 where id = $2`, serverDriverSpec(), r.drv.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- r.gw.UpsertDriver(ctx, storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)})
	}()
	// Let the write read the old collector and queue behind the row.
	deadline := time.Now().Add(15 * time.Second)
	for {
		var waiting bool
		if err := other.QueryRow(ctx, `select exists (select 1 from pg_stat_activity
			where pid <> pg_backend_pid() and datname = current_database() and wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the boot write finished without waiting on the driver row: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			var rows []string
			rs, _ := other.Query(ctx, `select coalesce(wait_event_type,'') || '/' || coalesce(wait_event,'') || ' ' || left(regexp_replace(query, '\s+', ' ', 'g'), 80) from pg_stat_activity where pid <> pg_backend_pid() and state <> 'idle'`)
			for rs.Next() {
				var s string
				_ = rs.Scan(&s)
				rows = append(rows, s)
			}
			rs.Close()
			t.Fatalf("the boot write never queued behind the driver row: %v", rows)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !r.heldBy(t, "edge-a") {
		t.Fatal("the boot write's collector did not land")
	}
	var n int
	if err := r.conn.QueryRow(ctx, `select count(*) from audit_log where verb = 'move' and resource = 'driver' and resource_id = $1`, r.drv.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("move rows = %d, want 1: the write changed the collector without the placement lock", n)
	}
}
