package storage_test

import (
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A parent reference a create, a draft or a move names is answered by the
// three-way split (#1964, applying ADR-1343 to every route that resolves a
// parent from a request body): a parent inside the write scope is used, one the
// caller can read but not write under is the truthful forbidden, and one the
// caller cannot read answers exactly what a parent that exists nowhere answers.
// The read set decides only which refusal is owed; it grants nothing.
//
// Each tier is driven through all three of its operations against one table of
// parent references, so the create, the draft that previews it and the move
// cannot drift apart on any case.

// nowhereUUID is a well-formed uuid that names no row on any tier.
const nowhereUUID = "00000000-0000-4000-8000-000000000000"

// parentCase is one parent reference and the refusal every operation owes it
// (nil: the operation is served).
type parentCase struct {
	name string
	ref  string
	want error
}

// parentCases builds the table from the tier's four rows and its two
// sentinels: writable is inside the write scope, readable is inside read only,
// unreadable is outside both, and its id is the same row by uuid.
func parentCases(writable, readable, unreadable, unreadableID string, forbidden, notFound error) []parentCase {
	return []parentCase{
		{"writable", writable, nil},
		{"readable, not writable", readable, forbidden},
		{"unreadable", unreadable, notFound},
		{"unreadable by uuid", unreadableID, notFound},
		{"nowhere", "nowhere", notFound},
		{"nowhere by uuid", nowhereUUID, notFound},
	}
}

// checkParentRefusals runs op over every case and holds the one property the
// split exists for: the unreadable rows and the absent ones answer the same
// error, word for word, so a refusal cannot be used to learn a name exists.
func checkParentRefusals(t *testing.T, op string, cases []parentCase, run func(name, ref string) error) {
	t.Helper()
	got := map[string]error{}
	for _, c := range cases {
		err := run(c.name, c.ref)
		got[c.name] = err
		switch {
		case c.want == nil && err != nil:
			t.Errorf("%s, parent %s: %v, want served", op, c.name, err)
		case c.want != nil && !errors.Is(err, c.want):
			t.Errorf("%s, parent %s: %v, want %v", op, c.name, err, c.want)
		}
	}
	nowhere := got["nowhere"]
	for _, name := range []string{"unreadable", "unreadable by uuid", "nowhere by uuid"} {
		if err := got[name]; nowhere == nil || err == nil || err.Error() != nowhere.Error() {
			t.Errorf("%s: parent %s answered %v and a parent that exists nowhere %v; they must be indistinguishable", op, name, err, nowhere)
		}
	}
}

func TestAComponentParentOutsideReadIsNotDisclosed(t *testing.T) {
	t.Parallel()
	gw, ctx := seededGateway(t)
	ctx = withRights(ctx, scope.Rights{}) // what a move gives its caller is not judged here

	rack := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "rack"}, all)
	rackWest := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "rack-west"}, all)
	rackFar := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "rack-far"}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "plate", ParentName: strptr("rack")}, all)

	read := scope.Set{IDs: []string{rack.ID, rackWest.ID}}
	write := scope.Set{IDs: []string{rack.ID}}
	cases := parentCases("rack", "rack-west", "rack-far", rackFar.ID,
		storage.ErrParentComponentForbidden, storage.ErrParentComponentNotFound)

	checkParentRefusals(t, "create", cases, func(name, ref string) error {
		_, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "probe-" + slug(name), ParentName: strptr(ref)}, read, write, all, all, all)
		return err
	})
	checkParentRefusals(t, "draft", cases, func(_, ref string) error {
		_, err := gw.RenderComponentDraftLabel(ctx, storage.ComponentLabelDraft{ProductName: "generic-device", Name: "probe", ParentName: ref}, read, write, all, all, all)
		return err
	})
	checkParentRefusals(t, "move", cases, func(_, ref string) error {
		_, err := gw.MoveComponent(ctx, "", "plate", storage.ComponentMove{ParentName: strptr(ref)}, read, write, all)
		return err
	})
}

func TestASystemParentOutsideReadIsNotDisclosed(t *testing.T) {
	t.Parallel()
	gw, ctx := seededGateway(t)
	ctx = withRights(ctx, scope.Rights{}) // what a move gives its caller is not judged here

	mk := func(spec storage.SystemSpec) *storage.System {
		t.Helper()
		s, err := gw.CreateSystem(ctx, "", spec, all, all, all)
		if err != nil {
			t.Fatalf("create system %s: %v", spec.Name, err)
		}
		return s
	}
	av := mk(storage.SystemSpec{Name: "av"})
	avWest := mk(storage.SystemSpec{Name: "av-west"})
	avFar := mk(storage.SystemSpec{Name: "av-far"})
	mk(storage.SystemSpec{Name: "sub-av", ParentName: strptr("av")})

	read := scope.Set{IDs: []string{av.ID, avWest.ID}}
	write := scope.Set{IDs: []string{av.ID}}
	cases := parentCases("av", "av-west", "av-far", avFar.ID,
		storage.ErrParentSystemForbidden, storage.ErrParentSystemNotFound)

	checkParentRefusals(t, "create", cases, func(name, ref string) error {
		_, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "probe-" + slug(name), ParentName: strptr(ref)}, read, write, all)
		return err
	})
	checkParentRefusals(t, "draft", cases, func(_, ref string) error {
		_, err := gw.RenderSystemDraftLabel(ctx, storage.SystemLabelDraft{Name: "probe", ParentName: ref}, read, write, all)
		return err
	})
	checkParentRefusals(t, "move", cases, func(_, ref string) error {
		_, err := gw.MoveSystem(ctx, "", "sub-av", storage.SystemMove{ParentName: strptr(ref)}, read, write, all)
		return err
	})
}

// TestALocationDraftAndMoveAgreeWithTheCreateOnTheParent is the location half:
// the create has answered this way since #1343, and the draft that previews it
// and the move now answer every case the same.
func TestALocationDraftAndMoveAgreeWithTheCreateOnTheParent(t *testing.T) {
	t.Parallel()
	gw, ctx := seededGateway(t)
	ctx = withRights(ctx, scope.Rights{}) // what a move gives its caller is not judged here

	east := mustCreate(t, gw, storage.LocationSpec{Name: "east", LocationType: "campus"}, all)
	west := mustCreate(t, gw, storage.LocationSpec{Name: "west", LocationType: "campus"}, all)
	far := mustCreate(t, gw, storage.LocationSpec{Name: "far", LocationType: "campus"}, all)
	mustCreate(t, gw, storage.LocationSpec{Name: "annex", LocationType: "building", ParentName: strptr("east")}, all)

	read := scope.Set{IDs: []string{east.ID, west.ID}}
	write := scope.Set{IDs: []string{east.ID}}
	cases := parentCases("east", "west", "far", far.ID, storage.ErrLocationForbidden, storage.ErrParentNotFound)

	checkParentRefusals(t, "create", cases, func(name, ref string) error {
		_, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "probe-" + slug(name), LocationType: "building", ParentName: strptr(ref)}, read, write)
		return err
	})
	checkParentRefusals(t, "draft", cases, func(_, ref string) error {
		_, err := gw.RenderLocationDraftLabel(ctx, storage.LocationLabelDraft{LocationTypeRef: "building", Name: "probe", ParentName: ref}, read, write)
		return err
	})
	checkParentRefusals(t, "move", cases, func(_, ref string) error {
		_, err := gw.MoveLocation(ctx, "", "annex", storage.LocationMove{ParentName: strptr(ref)}, read, write)
		return err
	})
}

// TestARootCreateRefusalIsNotAParentRefusal is #1499's storage half: a create
// that names no parent and has no grant that admits a root is refused with its
// own sentinel, so the API can say what would admit it, and that sentinel is
// never the one a readable parent outside the create scope earns. Both still
// unwrap to the tier's forbidden, so a caller that only asks "was this a 403"
// keeps its answer.
func TestARootCreateRefusalIsNotAParentRefusal(t *testing.T) {
	t.Parallel()
	gw, ctx := seededGateway(t)

	mustCreate(t, gw, storage.LocationSpec{Name: "east", LocationType: "campus"}, all)
	west := mustCreate(t, gw, storage.LocationSpec{Name: "west", LocationType: "campus"}, all)
	rack := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "rack"}, all)
	av, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av"}, all, all, all)
	if err != nil {
		t.Fatalf("create system: %v", err)
	}

	// A grant on one row of the tier, and one location grant at west: neither
	// admits a root with no location, and west's grant does not admit a root
	// placed at east, which the caller can read.
	compCreate := scope.Set{IDs: []string{rack.ID}, LocationIDs: []string{west.ID}}
	sysCreate := scope.Set{IDs: []string{av.ID}, LocationIDs: []string{west.ID}}

	type rootCase struct {
		op  string
		err error
	}
	var cases []rootCase
	for _, loc := range []*string{nil, strptr("east")} {
		where := "no location"
		if loc != nil {
			where = "a location outside the create grants"
		}
		_, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "loose", LocationName: loc}, all, compCreate, all, all, all)
		cases = append(cases, rootCase{"component root at " + where, err})
		_, err = gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "loose", LocationName: loc}, all, sysCreate, all)
		cases = append(cases, rootCase{"system root at " + where, err})
	}
	for i, c := range cases {
		root, parent, tier := storage.ErrComponentRootForbidden, storage.ErrParentComponentForbidden, storage.ErrComponentForbidden
		if i%2 == 1 {
			root, parent, tier = storage.ErrSystemRootForbidden, storage.ErrParentSystemForbidden, storage.ErrSystemForbidden
		}
		if !errors.Is(c.err, root) {
			t.Errorf("%s: %v, want %v", c.op, c.err, root)
		}
		if errors.Is(c.err, parent) {
			t.Errorf("%s: %v reads as a parent refusal", c.op, c.err)
		}
		if !errors.Is(c.err, tier) {
			t.Errorf("%s: %v no longer unwraps to %v", c.op, c.err, tier)
		}
	}

	// And the other way round: a readable parent outside create is never the
	// root refusal.
	_, err = gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "under", ParentName: strptr("rack")}, all, scope.Set{}, all, all, all)
	if !errors.Is(err, storage.ErrParentComponentForbidden) || errors.Is(err, storage.ErrComponentRootForbidden) {
		t.Errorf("component under a readable parent outside create: %v, want only %v", err, storage.ErrParentComponentForbidden)
	}
	_, err = gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "under", ParentName: strptr("av")}, all, scope.Set{}, all)
	if !errors.Is(err, storage.ErrParentSystemForbidden) || errors.Is(err, storage.ErrSystemRootForbidden) {
		t.Errorf("system under a readable parent outside create: %v, want only %v", err, storage.ErrParentSystemForbidden)
	}
}

// slug turns a case name into a name fragment a create accepts.
func slug(s string) string {
	b := []byte(s)
	out := make([]byte, 0, len(b))
	for _, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			out = append(out, c)
		case len(out) > 0 && out[len(out)-1] != '-':
			out = append(out, '-')
		}
	}
	for len(out) > 0 && out[len(out)-1] == '-' {
		out = out[:len(out)-1]
	}
	return string(out)
}
