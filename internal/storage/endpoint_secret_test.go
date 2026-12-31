package storage_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The endpoint keeps the exact secret a person picked, and it is one that
// applies to its component (#820, ADR-0820). Skipped under -short.

// pickFixture is a fleet to pick secrets in: the component "panel" is a child of
// "rack", which sits in room "r1" of building "hq"; "spare" sits in room "r2".
// Its endpoints are pinned to the outpost "edge-p".
type pickFixture struct {
	t   *testing.T
	ctx context.Context
	dsn string
	gw  *storage.PG
	ids map[string]string // location and component name -> id
}

func newPickFixture(t *testing.T) *pickFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	f := &pickFixture{t: t, ctx: ctx, dsn: dsn, gw: gw, ids: map[string]string{}}
	for _, l := range []storage.LocationSpec{
		{Name: "hq", LocationType: "building"},
		{Name: "r1", LocationType: "room", ParentName: strptr("hq")},
		{Name: "r2", LocationType: "room", ParentName: strptr("hq")},
	} {
		got, err := gw.CreateLocation(ctx, "", l, all, all)
		if err != nil {
			t.Fatal(err)
		}
		f.ids[l.Name] = got.ID
	}
	for _, c := range []storage.ComponentSpec{
		{Name: "rack", LocationName: strptr("r1")},
		{Name: "panel", LocationName: strptr("r1"), ParentName: strptr("rack")},
		{Name: "spare", LocationName: strptr("r2")},
	} {
		got, err := gw.CreateComponent(ctx, "", c, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		f.ids[c.Name] = got.ID
	}
	for _, n := range []string{"edge-p", "edge-q"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(snmpSpec)}); err != nil {
		t.Fatal(err)
	}
	return f
}

// secret adds an snmp-community secret named "comm" on an owner ("" is the
// platform) whose value is where it is owned, and returns its id.
func (f *pickFixture) secret(kind, owner string, edit ...func(*storage.SecretSpec)) string {
	f.t.Helper()
	spec := storage.SecretSpec{Name: "comm", SecretType: "snmp-community", OwnerKind: kind,
		Fields: map[string]string{"community": "of-" + kind + owner}}
	if owner != "" {
		spec.OwnerName = &owner
	}
	for _, e := range edit {
		e(&spec)
	}
	got, err := f.gw.CreateSecret(f.ctx, "", spec, all, scope.Set{All: true})
	if err != nil {
		f.t.Fatalf("create the %s secret of %q: %v", kind, owner, err)
	}
	return got.ID
}

func adminOnly(s *storage.SecretSpec) { yes := true; s.AdminSensitive = &yes }

var everySecret = storage.SecretUse{Read: all, Bind: all, Admin: scope.Set{All: true}}

// within is a caller who may see and bind the secrets of these places alone.
func (f *pickFixture) within(names ...string) storage.SecretUse {
	var s scope.Set
	for _, n := range names {
		s.IDs = append(s.IDs, f.ids[n])
	}
	return storage.SecretUse{Read: s, Bind: s}
}

// attach attaches the driver to panel with this reference.
func (f *pickFixture) attach(ref string, use storage.SecretUse) (*storage.Endpoint, error) {
	drv, comp, outpost := "snmp-scalar", f.ids["panel"], "edge-p"
	return f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs:     map[string]string{"host": "10.20.4.40", "community": ref},
		SecretRead: use.Read, SecretBind: use.Bind, SecretAdmin: use.Admin}, all)
}

func (f *pickFixture) mustAttach(ref string, use storage.SecretUse) *storage.Endpoint {
	f.t.Helper()
	ep, err := f.attach(ref, use)
	if err != nil {
		f.t.Fatalf("attach with %q: %v", ref, err)
	}
	return ep
}

func (f *pickFixture) update(ep *storage.Endpoint, inputs map[string]string, use storage.SecretUse) (*storage.Endpoint, error) {
	return f.gw.UpdateEndpoint(f.ctx, "", ep.ID, storage.EndpointPatch{Inputs: inputs,
		SecretRead: use.Read, SecretBind: use.Bind, SecretAdmin: use.Admin}, all, all)
}

// sent is the community an outpost is sent for the endpoint, "" for none.
func (f *pickFixture) sent(outpost string, ep *storage.Endpoint) string {
	f.t.Helper()
	wl, err := f.gw.OutpostWorklist(f.ctx, outpost)
	if err != nil {
		f.t.Fatal(err)
	}
	got, tasks := map[string]bool{}, 0
	for _, task := range wl.Tasks {
		if task.EndpointID == ep.ID {
			got[task.Secrets["community"]["community"]] = true
			tasks++
		}
	}
	if tasks == 0 || len(got) != 1 {
		f.t.Fatalf("%s holds %d tasks of the endpoint, sent %v, want one answer", outpost, tasks, got)
	}
	for v := range got {
		return v
	}
	return ""
}

func (f *pickFixture) wantSent(what string, ep *storage.Endpoint, want string) {
	f.t.Helper()
	if got := f.sent("edge-p", ep); got != want {
		f.t.Errorf("%s: the outpost is sent %q, want %q", what, got, want)
	}
}

// stored is the endpoint's community input as the row holds it.
func (f *pickFixture) stored(ep *storage.Endpoint) string {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = conn.Close(f.ctx) }()
	var ref string
	if err := conn.QueryRow(f.ctx, `select inputs->>'community' from endpoint where id = $1`, ep.ID).Scan(&ref); err != nil {
		f.t.Fatal(err)
	}
	return ref
}

// An endpoint keeps the secret it was given when another of the same name is
// added, nearer or farther.
func TestAnEndpointKeepsThePickedSecret(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	picked := f.secret("location", "r1")
	ep := f.mustAttach("comm", everySecret)
	if got := f.stored(ep); got != picked {
		t.Errorf("the endpoint holds %q, want the picked secret's id %q", got, picked)
	}
	f.wantSent("after the attach", ep, "of-locationr1")
	for _, owner := range [][2]string{{"component", "panel"}, {"component", "rack"}, {"location", "hq"}, {"platform", ""}} {
		f.secret(owner[0], owner[1])
		f.wantSent("after a "+owner[0]+" secret of the same name on "+owner[1], ep, "of-locationr1")
	}
	// A run of a poll masks what the outpost was sent, from the same secret.
	run, err := f.gw.PlanEndpointRun(f.ctx, "", ep.ID, "scalars", all, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Sealed) != 1 || run.Sealed[0] != "of-locationr1" {
		t.Errorf("a run masks %v, want the secret the outpost was sent", run.Sealed)
	}
	// Deleting it leaves the endpoint with none: another of the name is not taken.
	if err := f.gw.DeleteSecret(f.ctx, "", picked, all, all, scope.Set{All: true}, true); err != nil {
		t.Fatal(err)
	}
	f.wantSent("after the picked secret is deleted", ep, "")
}

// Of several secrets with one name that apply, the nearest is picked: the
// component's own, then its parent's, its location's, its location's parent's,
// and the platform's.
func TestANamePicksTheNearestSecretThatApplies(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	far := [][2]string{{"platform", ""}, {"location", "hq"}, {"location", "r1"}, {"component", "rack"}, {"component", "panel"}}
	for _, o := range far {
		id := f.secret(o[0], o[1])
		ep := f.mustAttach("comm", everySecret)
		if got := f.stored(ep); got != id {
			t.Errorf("with a secret on %s %s the endpoint holds %q, want that one, %q", o[0], o[1], got, id)
		}
		f.wantSent(o[0]+" "+o[1], ep, "of-"+o[0]+o[1])
		if err := f.gw.DeleteEndpoint(f.ctx, "", ep.ID, all, all); err != nil {
			t.Fatal(err)
		}
	}
}

// Any secret that applies can be picked by its id, the nearest or not.
func TestAnIDPicksThatSecret(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	platform := f.secret("platform", "")
	f.secret("component", "panel")
	ep := f.mustAttach(platform, everySecret)
	f.wantSent("picked by id", ep, "of-platform")
	// An edit moves it to another by id too.
	hq := f.secret("location", "hq")
	if _, err := f.update(ep, map[string]string{"community": hq}, everySecret); err != nil {
		t.Fatal(err)
	}
	f.wantSent("moved by id", ep, "of-locationhq")
}

const notYours = "does not exist or is not yours to use here"

// A secret the caller can see but that does not apply to the component is
// refused, by name and by id, in the words used for one that does not exist.
func TestASecretThatDoesNotApplyIsRefused(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	missing := func() string {
		_, err := f.attach("no-such", everySecret)
		if err == nil {
			t.Fatal("a missing secret was attached")
		}
		return err.Error()
	}()
	if !strings.Contains(missing, notYours) {
		t.Fatalf("a missing secret answers %q, want %q in it", missing, notYours)
	}
	ids := []string{f.secret("location", "r2"), f.secret("component", "spare")}
	for _, ref := range append(ids, "comm") {
		if _, err := f.attach(ref, everySecret); !errors.Is(err, storage.ErrAttachInvalid) || err.Error() != missing {
			t.Errorf("a secret of another place, sent as %q, answers %v, want what a missing one answers", ref, err)
		}
	}
	// With one that applies beside them, that is the one picked.
	id := f.secret("location", "hq")
	if got := f.stored(f.mustAttach("comm", everySecret)); got != id {
		t.Errorf("the endpoint holds %q, want the one that applies, %q", got, id)
	}
}

// The caller's rights are checked on the one secret that applies nearest. When
// they may not see it, the attach is refused as for a missing one, and no other
// secret of the name is used, not even one they can see.
func TestTheNearestSecretOutOfReachIsRefused(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	_, missing := f.attach("no-such", everySecret)
	refused := func(what string, use storage.SecretUse) {
		t.Helper()
		if ep, err := f.attach("comm", use); !errors.Is(err, storage.ErrAttachInvalid) || err.Error() != missing.Error() {
			t.Errorf("%s: %+v, err %v, want what a missing secret answers", what, ep, err)
		}
	}
	platform := f.secret("platform", "")
	f.secret("component", "rack")
	// Seen: the one of another room, which does not apply. Not seen: the one that does.
	f.secret("location", "r2")
	refused("sees only one that does not apply", f.within("r2"))

	// An admin-only secret nearest hides from a caller without the tier, who
	// could use the platform's.
	f.secret("component", "panel", adminOnly)
	noTier := storage.SecretUse{Read: all, Bind: all}
	refused("the nearest is admin only", noTier)
	if got := f.stored(f.mustAttach(platform, noTier)); got != platform {
		t.Errorf("the platform's picked by id is held as %q, want %q", got, platform)
	}
}

// With the admin tier, an admin-only secret is picked, and delivered.
func TestAnAdminOnlySecretIsPickedWithTheTier(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("platform", "")
	id := f.secret("component", "panel", adminOnly)
	ep := f.mustAttach("comm", everySecret)
	if got := f.stored(ep); got != id {
		t.Errorf("the endpoint holds %q, want the admin-only one %q", got, id)
	}
	f.wantSent("the admin-only secret", ep, "of-componentpanel")
}

// A secret the caller may see but not bind is refused by name, and one the
// input's type does not fit is too. Neither falls back to another of the name.
func TestThePickedSecretMustFitAndBeBindable(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("platform", "")
	f.secret("location", "r1")
	elsewhere := f.within("r2")
	if _, err := f.attach("comm", storage.SecretUse{Read: all, Bind: elsewhere.Bind}); !errors.Is(err, storage.ErrSecretForbidden) || !strings.Contains(err.Error(), "secret:bind") {
		t.Errorf("a secret the caller may not bind: %v, want ErrSecretForbidden naming secret:bind", err)
	}
	f.secret("component", "panel", func(s *storage.SecretSpec) {
		s.SecretType, s.Fields = "basic-auth", map[string]string{"username": "u", "password": "p"}
	})
	if _, err := f.attach("comm", everySecret); !errors.Is(err, storage.ErrAttachInvalid) || !strings.Contains(err.Error(), "needs a snmp-community secret") {
		t.Errorf("the nearest is of another type: %v, want a refusal naming the type", err)
	}
}

// An edit that leaves the secret alone keeps the one the endpoint holds,
// whatever else has the name now. So does one that sends back its name.
func TestAnEditKeepsTheHeldSecret(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	held := f.secret("location", "r1")
	ep := f.mustAttach("comm", everySecret)
	near := f.secret("component", "panel")
	for what, inputs := range map[string]map[string]string{
		"another input": {"host": "10.20.4.41"},
		"the same name": {"host": "10.20.4.42", "community": "comm"},
	} {
		if _, err := f.update(ep, inputs, everySecret); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got := f.stored(ep); got != held {
			t.Errorf("%s: the endpoint holds %q, want the one it had, %q", what, got, held)
		}
	}
	label := "Front panel"
	if _, err := f.gw.UpdateEndpoint(f.ctx, "", ep.ID, storage.EndpointPatch{Label: &label}, all, all); err != nil {
		t.Fatalf("a label edit by a caller with no secret rights: %v", err)
	}
	// An address edit sends the held secret somewhere new, so the editor's rights
	// are checked on that one, not on another of the name they could use.
	if _, err := f.update(ep, map[string]string{"host": "10.20.4.43"}, f.within("panel")); !errors.Is(err, storage.ErrEndpointPatchInvalid) || !strings.Contains(err.Error(), notYours) {
		t.Errorf("an address edit by a caller who may not see the held secret: %v, want the refusal", err)
	}
	if _, err := f.update(ep, map[string]string{"community": near}, f.within("panel")); err != nil {
		t.Errorf("a caller moves the endpoint to a secret of theirs: %v", err)
	}
	f.wantSent("after the move", ep, "of-componentpanel")
}

// A component that moves away from its secret's owner is sent it no more, and is
// sent no other in its place. When it moves back, it is sent the same one again.
func TestAMoveAwayFromTheSecretsOwnerStopsIt(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("location", "r1")
	ep := f.mustAttach("comm", everySecret)
	f.secret("location", "r2")
	f.secret("platform", "")
	move := func(room string) {
		t.Helper()
		if _, err := f.gw.MoveComponent(f.ctx, "", f.ids["panel"], storage.ComponentMove{LocationName: &room, ParentName: strptr(""), Secrets: everySecret}, all, all, all); err != nil {
			t.Fatalf("move to %s: %v", room, err)
		}
	}
	move("r2")
	f.wantSent("away", ep, "")
	if _, err := f.update(ep, map[string]string{"host": "10.20.4.44"}, everySecret); !errors.Is(err, storage.ErrEndpointPatchInvalid) || !strings.Contains(err.Error(), notYours) {
		t.Errorf("an address edit with a secret that no longer applies: %v, want the refusal", err)
	}
	move("r1")
	f.wantSent("back", ep, "of-locationr1")
	move("r2")
	if _, err := f.update(ep, map[string]string{"community": "comm"}, everySecret); err != nil {
		t.Fatalf("pick again after a move: %v", err)
	}
	f.wantSent("picked again", ep, "of-locationr2")
}

// A change of collector takes the right to bind the secret the endpoint holds,
// and that one alone. The right is asked for even while the secret does not
// apply to the component, because the component can move back.
func TestAChangeOfCollectorChecksTheHeldSecret(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("location", "r1")
	drv, comp := "snmp-scalar", f.ids["panel"]
	ep, err := f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp,
		Inputs: map[string]string{"host": "10.20.4.40", "community": "comm"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all)
	if err != nil {
		t.Fatal(err)
	}
	f.secret("location", "hq")
	f.secret("component", "panel", adminOnly)
	bind := func(outpost string, use storage.SecretUse) error {
		_, err := f.gw.SetOutpostBinding(f.ctx, "", "component", f.ids["panel"], &outpost, storage.AnyOutpost, all, all, true, use)
		return err
	}
	// It names another of the name the caller may use; the held one they may not.
	if err := bind("edge-p", f.within("panel")); !errors.Is(err, storage.ErrSecretForbidden) || !strings.Contains(err.Error(), `secret "comm"`) {
		t.Errorf("a caller who may not bind the held secret: %v, want ErrSecretForbidden naming it", err)
	}
	// The admin-only one of the name is not what the endpoint holds.
	if err := bind("edge-p", f.within("r1")); err != nil {
		t.Errorf("a caller who may bind the held secret: %v", err)
	}
	if got := f.sent("edge-p", ep); got != "of-locationr1" {
		t.Errorf("the new collector is sent %q, want the held secret", got)
	}
	room := "r2"
	if _, err := f.gw.MoveComponent(f.ctx, "", f.ids["panel"], storage.ComponentMove{LocationName: &room, ParentName: strptr("")}, all, all, all); err != nil {
		t.Fatalf("a move that keeps the collector: %v", err)
	}
	if err := bind("edge-q", f.within("panel", "r2")); !errors.Is(err, storage.ErrSecretForbidden) {
		t.Errorf("a new collector while the held secret does not apply: %v, want ErrSecretForbidden", err)
	}
}

// An endpoint that still holds a secret's name is never sent a secret. An edit
// says to pick it again, and picking it again mends it.
func TestAStoredNameIsNotDelivered(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("component", "panel")
	ep := f.mustAttach("comm", everySecret)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(f.ctx) }()
	if _, err := conn.Exec(f.ctx, `update endpoint set inputs = inputs || '{"community": "comm"}' where id = $1`, ep.ID); err != nil {
		t.Fatal(err)
	}
	f.wantSent("held by name", ep, "")
	if _, err := f.update(ep, map[string]string{"host": "10.20.4.45"}, everySecret); !errors.Is(err, storage.ErrEndpointPatchInvalid) || !strings.Contains(err.Error(), "picked again") {
		t.Errorf("an edit that leaves the name: %v, want a refusal that says to pick the secret again", err)
	}
	if _, err := f.update(ep, map[string]string{"community": "comm"}, everySecret); err != nil {
		t.Fatalf("pick it again: %v", err)
	}
	f.wantSent("picked again", ep, "of-componentpanel")
}

// A planned system's components are made in its location, so the check before a
// plan looks at the secret that applies there, as the write does.
func TestAPlanChecksTheSecretThatApplies(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	disp := storagetest.MintProduct(t, f.ctx, f.gw, "display")
	std, sysType := "pick-room", "meeting"
	holdStandard(t, f.gw, storage.StandardFromTemplate{Template: "pick-room-template", Name: std, Label: "Pick Room", Slots: []storage.TemplateSlot{
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}}},
	}})
	f.secret("location", "r1")
	f.secret("location", "r2")
	drv := "snmp-scalar"
	room := func(name, location string) []storage.PlannedSystem {
		return []storage.PlannedSystem{{System: storage.SystemSpec{Name: name, SystemTypeID: &sysType, StandardID: &std, LocationName: &location},
			Components: []storage.PlannedComponent{{Slot: "screen", Component: storage.ComponentSpec{ProductName: &disp.Name},
				Endpoints: []storage.EndpointSpec{{Driver: &drv, Inputs: map[string]string{"host": "10.20.4.50", "community": "comm"}}}}}}}
	}
	sc := storage.NewPlanScopes(func(resource, action string, _ ...string) scope.Set {
		if resource == "secret" && action == "bind" {
			return scope.Set{IDs: []string{f.ids["r1"]}}
		}
		return all
	})
	for location, want := range map[string]error{"r1": nil, "r2": storage.ErrSecretForbidden} {
		systems := room("plan-"+location, location)
		check := f.gw.CheckPlanReach(f.ctx, systems, sc)
		_, write := f.gw.BatchCreatePlannedSystems(f.ctx, "", systems, sc, false)
		for what, err := range map[string]error{"check": check, "write": write} {
			if (want == nil) != (err == nil) || !errors.Is(err, want) {
				t.Errorf("a room in %s, the %s: %v, want %v", location, what, err, want)
			}
		}
	}
}

// A preview has no component. It takes a secret's id, and a name only one
// secret the caller can use goes by.
func TestAPreviewTakesASecretsID(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.secret("platform", "")
	near := f.secret("component", "panel")
	preview := func(ref string, use storage.SecretUse) (*storage.PreviewPlan, error) {
		return f.gw.PlanDriverPreview(f.ctx, "", storage.PreviewInput{Outpost: "edge-p", Driver: "snmp-scalar",
			Inputs: map[string]string{"host": "10.20.4.40", "community": ref}, OutpostRead: all, Secrets: use})
	}
	plan, err := preview(near, everySecret)
	if err != nil {
		t.Fatalf("a preview by id: %v", err)
	}
	if got := plan.Tasks[0].Secrets["community"]["community"]; got != "of-componentpanel" {
		t.Errorf("a preview by id is sent %q, want that secret", got)
	}
	if _, err := preview("comm", everySecret); !errors.Is(err, storage.ErrAttachInvalid) || !strings.Contains(err.Error(), "give the secret's id") {
		t.Errorf("a preview by a shared name: %v, want a refusal that asks for the id", err)
	}
	if plan, err = preview("comm", f.within("panel")); err != nil || plan.Tasks[0].Secrets["community"]["community"] != "of-componentpanel" {
		t.Errorf("a preview by a name the caller has one of: %+v, %v", plan, err)
	}
	if _, err := preview(near, f.within("r2")); !errors.Is(err, storage.ErrAttachInvalid) {
		t.Errorf("a preview by the id of a secret out of reach: %v, want ErrAttachInvalid", err)
	}
}
