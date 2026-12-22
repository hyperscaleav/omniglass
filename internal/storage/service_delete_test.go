package storage_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
)

// An outpost delete that is refused ends none of its platform component's
// links, even one that ends them in parts (#3820). Each part commits on its
// own, so the delete makes every refusal it can before the first part: here,
// the endpoints that fall back to the server carry a secret the caller may
// not bind.
func TestARefusedOutpostDeleteEndsNoLinkEvenInParts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	o, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-x"}, all, all)
	must(o, err)
	if o.PlatformComponentID == nil {
		t.Fatal("edge-x has no platform component")
	}
	// An attached endpoint edge-x collects through a place binding: the
	// delete moves it back to the server, with its secret.
	must(gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "site-l", LocationType: "campus"}, all, all))
	must(gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp-c", LocationName: strptr("site-l")}, all, all, all, all, all))
	must(gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)}))
	must(gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, true))
	drv, comp, x := "snmp-scalar", "amp-c", "edge-x"
	must(gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
		Inputs: map[string]string{"host": "10.20.4.40", "community": "lab-community"}, SecretRead: all, SecretBind: all, CanAdmin: true}, all))
	must(gw.SetOutpostBinding(ctx, "", "location", "site-l", &x, all, all, true, allSecrets))

	// Two records edge-x keeps, each reaching a rule series, so a delete
	// capped at one series a part ends them in two parts.
	must(gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, all))
	for i, name := range []string{"dev-a", "dev-b"} {
		must(gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all))
		rec := "zr-" + string(rune('1'+i))
		rel, err := gw.CreateRelationship(ctx, "", manage("edge-x", rec, name), allRelScopes())
		must(rel, err)
		bindComponents(t, gw, "lamp-on", name)
		if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: *o.PlatformComponentID,
			Key: "power-state", Instance: rec, Value: "on", Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{Relationship: rel.ID}}}); err != nil {
			t.Fatal(err)
		}
	}
	gw.ExportSetLinkSeriesCap(1)

	noBind := storage.SecretUse{Read: all}
	if err := gw.DeleteOutpost(ctx, "", "edge-x", all, all, noBind); !errors.Is(err, storage.ErrSecretForbidden) {
		t.Fatalf("deleting edge-x without secret:bind = %v, want ErrSecretForbidden", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var live int
	if err := conn.QueryRow(ctx, `select count(*) from manages_relationship where upstream_component_id = $1::uuid and ended_at is null`,
		*o.PlatformComponentID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 2 {
		t.Errorf("edge-x's live links = %d after its refused delete, want both still standing", live)
	}
}

// A component delete locks the component's row before the rules' keys
// (#3820). A rule write bound to the component locks that row first and
// the keys after, so a delete taking them the other way round could wait on
// the row while holding the keys the rule write waits for, and Postgres
// would abort one of them. Here a transaction holds the row the way a bound
// rule write does: the delete must wait on it without holding the keys.
func TestAComponentDeleteLocksItsRowBeforeTheRulesKeys(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "dev-gone"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `select 1 from component where name = 'dev-gone' for no key update`); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- f.gw.DeleteComponent(f.ctx, "", "dev-gone", f.all, f.all) }()
	waiting := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !waiting; time.Sleep(10 * time.Millisecond) {
		waiting = len(f.rows(t, `select 1 from pg_stat_activity where wait_event_type = 'Lock'
			and datname = current_database()`)) > 0
	}
	if !waiting {
		t.Fatal("the delete never waited on the component's row")
	}
	var got bool
	if err := tx.QueryRow(f.ctx, `select pg_try_advisory_xact_lock(hashtextextended('event-rule/keys', 0))`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Error("the delete held the rules' keys while it waited on the component's row, want the row first")
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-deleted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the delete never finished")
	}
}

// Each part of a service's delete reads its next live links (#3820). It
// searches them by the service and id among the live rows only, so a part
// stops after the rows it takes, however many links the service ever had.
func TestAServiceDeletePartSearchesOnlyItsLiveLinks(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	for typ, index := range map[string]string{
		"manages":   "manages_relationship_live_upstream_idx",
		"schedules": "schedules_relationship_live_upstream_idx",
	} {
		plan, err := accesspath.Explain(r.ctx, conn, storage.ExportLiveServiceLinks(typ), r.service, 501)
		if err != nil {
			t.Fatal(err)
		}
		if ok, why := plan.MustReach(typ+"_relationship", index); !ok {
			t.Errorf("a part's read of the %s links: %s", typ, why)
		}
	}
}
