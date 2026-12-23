package storage_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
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

// A component delete takes the rules' keys before the component's row (#3820,
// Locking). A rule edit holds the keys while it writes rows that name the
// component, so a delete that held the row while it waited for the keys would
// wait on the edit, and the edit on it. Here a transaction holds the keys the
// way an edit does: the delete must wait without holding the row.
func TestAComponentDeleteTakesTheRulesKeysBeforeItsRow(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	gone, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "dev-gone"}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := connectDSN(t, f.dsn).Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended('event-rule/keys', 0))`); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- f.gw.DeleteComponent(f.ctx, "", "dev-gone", f.all, f.all) }()
	waitersReach(t, f.ctx, connectDSN(t, f.dsn), 1)
	if _, err := tx.Exec(f.ctx, `select 1 from component where id = $1::uuid for key share nowait`, gone.ID); err != nil {
		t.Errorf("the delete held the component's row while it waited for the rules' keys (%v), want the keys first", err)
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

// Before a service is deleted, the person is told how many components lose
// history with it (#3820). A component counts when it shows something the
// service keeps under a record: a value, an event or a log line, through a
// live relationship or an ended one, once however many records it was linked
// by. One that shows nothing of it does not. The delete then takes exactly
// that history, and what a component reported itself stays.
func TestAServiceDeleteTakesTheHistoryItsPreviewCounts(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	want := func(n int, when string) {
		t.Helper()
		got, err := r.gw.PreviewDeleteComponent(r.ctx, "meetings-cloud", r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		if got != n {
			t.Errorf("%s: %d components lose history, want %d", when, got, n)
		}
	}
	link := func(record, component string) string {
		t.Helper()
		rel, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", record, component), allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		return rel.ID
	}
	end := func(rel string) {
		t.Helper()
		if err := r.gw.EndRelationship(r.ctx, "", rel, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"by-metric", "by-event", "by-line", "by-ended", "too-late", "silent"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
	}
	want(0, "a live relationship whose record reported nothing")

	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	want(1, "a property through a live relationship")

	now := func() time.Time { return time.Now().UTC() }
	rel := link("zr-2", "by-metric")
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Instance: r.rec(t, "zr-2"), Value: 9, Source: "feed", TS: now(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
		t.Fatal(err)
	}
	want(2, "and a metric")
	rel = link("zr-3", "by-event")
	if err := r.gw.InsertEvents(r.ctx, storage.PushWriter(), []storage.EventWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "rule-fired", Instance: r.rec(t, "zr-3"), Message: "call ended", Source: "feed", TS: now(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
		t.Fatal(err)
	}
	want(3, "and an event")
	link("zr-4", "by-line")
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.service, Instance: r.rec(t, "zr-4"), Source: "syslog", Message: "joined", TS: now()}}); err != nil {
		t.Fatal(err)
	}
	want(4, "and a log line")

	// zr-5 described by-ended while it reported, then too-late, during which
	// it reported nothing, and is linked to nothing when it reports again.
	rel = link("zr-5", "by-ended")
	r.keepPropertyFor(t, r.service, rel, "zr-5", "power-state", "on")
	end(rel)
	end(link("zr-5", "too-late"))
	r.keepPropertyFor(t, r.service, "", "zr-5", "power-state", "off")
	want(5, "and a property inside an ended relationship's time, but none for one that ended with nothing in its time")

	link("zr-6", "silent")
	link("zr-7", "by-metric")
	r.keepPropertyFor(t, r.service, "", "zr-7", "power-state", "on")
	want(5, "a second record of a component already counted, and one that reported nothing")

	// What proj-1 reports itself is no history of the service's.
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.projector,
		Key: "power-state", Value: "off", Source: "own-port", TS: now().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	rng := storage.HistoryRange{Since: now().Add(-2 * time.Hour), Until: now().Add(time.Hour)}
	shown := func(component string) int {
		t.Helper()
		events, err := r.gw.ListComponentEvents(r.ctx, component, rng, 50, storage.EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		lines, err := r.gw.ListComponentLogs(r.ctx, component, rng, 50, storage.LogFilter{})
		if err != nil {
			t.Fatal(err)
		}
		power, err := r.gw.ListPropertySeries(r.ctx, "component", component, "power-state", 2*time.Hour, 50)
		if err != nil {
			t.Fatal(err)
		}
		hours, err := r.gw.ListMetricSeriesRange(r.ctx, "component", component, "light-source-hours", storage.SeriesRange{From: rng.Since, To: rng.Until, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range events {
			if e.Message == "call ended" {
				n++
			}
		}
		return n + len(lines) + len(power) + len(hours)
	}
	counted := []string{"by-metric", "by-event", "by-line", "by-ended"}
	for _, c := range counted {
		if shown(c) == 0 {
			t.Errorf("%s shows nothing the service keeps, so counting it is wrong", c)
		}
	}
	if n := shown(r.projectorN); n != 2 {
		t.Errorf("proj-1 shows %d values, want its own and the service's", n)
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	for _, c := range counted {
		if n := shown(c); n != 0 {
			t.Errorf("%s still shows %d rows once the service is deleted, want none: the preview counted it as losing them", c, n)
		}
	}
	if n := shown(r.projectorN); n != 1 {
		t.Errorf("proj-1 shows %d values once the service is deleted, want only its own", n)
	}
}

// Deleting an outpost takes its platform component, so its preview counts the
// components that show history kept there (#3820).
func TestAnOutpostDeletePreviewCountsWhatItsPlatformComponentKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-x"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{0, 1} {
		got, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-x", r.all, r.all)
		if err != nil || got != want {
			t.Errorf("deleting edge-x costs %d components their history (%v), want %d", got, err, want)
		}
		if want == 1 {
			break
		}
		rel, err := r.gw.CreateRelationship(r.ctx, "", manage("edge-x", "zr-9", r.projectorN), allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		r.keepPropertyFor(t, *o.PlatformComponentID, rel.ID, "zr-9", "power-state", "on")
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-gone", r.all, r.all); !errors.Is(err, storage.ErrOutpostNotFound) {
		t.Errorf("previewing the delete of no outpost = %v, want ErrOutpostNotFound", err)
	}
	if _, err := r.gw.PreviewDeleteOutpost(r.ctx, "edge-x", r.all, scope.Set{}); !errors.Is(err, storage.ErrOutpostForbidden) {
		t.Errorf("previewing the delete of an outpost the caller may not delete = %v, want ErrOutpostForbidden", err)
	}
}

// A service that fills a slot and keeps records is deleted in parts (#3820,
// #3755). Its links end part by part, and it leaves the slot only with its
// row, in the last part: until then it is still there, so the slot still holds
// it. The fill's end is audited once, however many parts the delete took.
func TestAServiceDeletedInPartsLeavesItsSlotInTheLast(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "platform"}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignSlot(r.ctx, "", "room-101", "platform", "meetings-cloud", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dev-a", "dev-b"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-"+name, name), allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	const fills = `select f.id::text from slot_fill f join membership_relationship m on m.id = f.membership_relationship_id where m.upstream_component_id = $1::uuid`
	before := r.rows(t, fills, r.service)
	if len(before) != 1 {
		t.Fatalf("meetings-cloud fills %d slots, want 1", len(before))
	}
	r.gw.ExportSetLinkSeriesCap(1)
	var held []int
	r.gw.ExportSetLinkHook(func(stage string) {
		if stage == "locked" {
			held = append(held, len(r.rows(t, fills, r.service)))
		}
	})
	if err := r.gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportSetLinkHook(nil)
	if len(held) < 2 || slices.Contains(held, 0) {
		t.Errorf("the slot held meetings-cloud %v times as each part began, want it held in all of several parts", held)
	}
	if got := r.rows(t, fills, r.service); len(got) != 0 {
		t.Errorf("meetings-cloud still fills %d slots after its delete", len(got))
	}
	if got := r.rows(t, `select resource_id from audit_log where verb = 'delete' and resource = 'slot_fill'`); !slices.Equal(got, before) {
		t.Errorf("audited fill deletes = %v, want the one fill %v, once", got, before)
	}
}

// A delete that stops half-way loses no history (#3820). A service's links end
// in runs that each commit, before its row goes. Here the caller goes away
// after the first: the service still stands, the link that run ended reads as
// ended, not deleted, both components still show what the service kept about
// them, and the match does not make the ended link again. Running the delete
// again finishes it.
func TestAServiceDeleteThatStopsHalfWayKeepsItsHistory(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "dev-b"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	second, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-2", "dev-b"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	r.keepPropertyFor(t, r.service, r.rel, "zr-1", "power-state", "on")
	r.keepPropertyFor(t, r.service, second.ID, "zr-2", "power-state", "on")
	shown := func(component string) int {
		t.Helper()
		got, err := r.gw.ListPropertySeries(r.ctx, "component", component, "power-state", time.Hour, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	r.gw.ExportSetLinkSeriesCap(1)
	ctx, stop := context.WithCancel(r.ctx)
	defer stop()
	parts := 0
	r.gw.ExportSetLinkHook(func(stage string) {
		if stage == "reach" {
			if parts++; parts == 2 {
				stop()
			}
		}
	})
	if err := r.gw.DeleteComponent(ctx, "", "meetings-cloud", r.all, r.all); !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted delete = %v, want it stopped", err)
	}
	r.gw.ExportSetLinkHook(nil)
	const links = `select case when ended_at is null then 'live' else 'ended' end from manages_relationship where upstream_component_id = $1::uuid order by 1`
	if got := r.rows(t, links, r.service); !slices.Equal(got, []string{"ended", "live"}) {
		t.Errorf("the service's links = %v after the delete stopped half-way, want both there, one ended and one live", got)
	}
	for _, c := range []string{r.projectorN, "dev-b"} {
		if n := shown(c); n != 1 {
			t.Errorf("%s shows %d of the service's values after the delete stopped half-way, want its 1", c, n)
		}
	}
	if n := r.rows(t, `select 1 from match_ended where service_id = $1::uuid`, r.service); len(n) != 1 {
		t.Errorf("the match remembers %d ended links, want the 1 that ended, so it does not make it again", len(n))
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all); err != nil {
		t.Fatalf("the delete run again: %v", err)
	}
	if got := r.rows(t, links, r.service); len(got) != 0 {
		t.Errorf("the service's links = %v after the delete finished, want none", got)
	}
	for _, c := range []string{r.projectorN, "dev-b"} {
		if n := shown(c); n != 0 {
			t.Errorf("%s still shows %d of the service's values once it is deleted", c, n)
		}
	}
}

// Whether a row a service holds is one of its records' is asked by the service,
// the key and the value, of ended relationships too (#3820). A booking service
// schedules thousands, so its table answers by an index on all three, as the
// manages table does; one on the service alone would walk every row it has.
func TestTheOwnRecordProbeUsesAnIndexOnTheWholeRecord(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	plan, err := accesspath.Explain(r.ctx, connectDSN(t, r.dsn), storage.ExportOwnRecordProbe(), r.service, r.rec(t, "zr-1"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, why := plan.MustReach("schedules_relationship", "schedules_relationship_upstream_record_idx"); !ok {
		t.Errorf("the probe of schedules_relationship: %s", why)
	}
}

// An outpost whose platform component fills a slot is refused by name even
// when the fill commits after the delete first looked (#3820). Here another
// session holds the component's row with a fill not yet committed: the delete
// sees none, waits for the row, and must look again once it has it.
func TestAnOutpostDeleteSeesAFillThatLandsWhileItWaits(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-x"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "edge"}); err != nil {
		t.Fatal(err)
	}
	tx, err := connectDSN(t, r.dsn).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	if _, err := tx.Exec(r.ctx, `with m as (
			insert into membership_relationship (upstream_component_id, downstream_system_id, by)
			select $1::uuid, id, 'seed' from system where name = 'room-101' returning id, downstream_system_id)
		insert into slot_fill (system_id, slot_id, position, membership_relationship_id)
		select m.downstream_system_id, sl.id, 1, m.id from m, system_slot sl where sl.name = 'edge'`, *o.PlatformComponentID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- r.gw.DeleteOutpost(r.ctx, "", "edge-x", r.all, r.all, allSecrets) }()
	waitersReach(t, r.ctx, connectDSN(t, r.dsn), 1)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-deleted:
		if !errors.Is(err, storage.ErrReferenced) {
			t.Errorf("deleting edge-x = %v, want ErrReferenced: its platform component fills a slot", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the delete never finished")
	}
}
