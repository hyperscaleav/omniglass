package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// Moving something needs the rights you would have over it after the move
// (#4446). The shipped roles are driven through the API
// (TestMovingASystemNeedsTheRightsHeldInItsNewPlace and its neighbors); here
// are what comes along, two writes at once, and what the check costs.

// withRights is ctx for a caller whose grants give them rights.
func withRights(ctx context.Context, rights scope.Rights) context.Context {
	return storage.WithPlaceRights(ctx, func() (scope.Rights, error) { return rights, nil })
}

// over is one right held at a location.
func over(location string) scope.Rights {
	at := []scope.Set{{LocationIDs: []string{location}}}
	return scope.Rights{Locations: []scope.Set{{IDs: []string{location}}}, Systems: at, Components: at}
}

// placeRig is a fleet on two campuses, by name.
type placeRig struct {
	t    *testing.T
	gw   *storage.PG
	ctx  context.Context
	dsn  string
	conn *pgx.Conn
	ids  map[string]string
}

func newPlaceRig(t *testing.T) *placeRig {
	t.Helper()
	gw, ctx, dsn := seededGatewayDSN(t)
	r := &placeRig{t: t, gw: gw, ctx: ctx, dsn: dsn, conn: connectDSN(t, dsn), ids: map[string]string{}}
	for _, l := range [][3]string{{"here", "campus", ""}, {"there", "campus", ""}, {"here-b", "building", "here"}, {"there-b", "building", "there"}} {
		loc, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: l[0], LocationType: l[1], ParentName: nameOrNil(l[2])}, all, all)
		r.must(err)
		r.ids[l[0]] = loc.ID
	}
	return r
}

func nameOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *placeRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *placeRig) system(name, location, parent string) {
	r.t.Helper()
	s, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: name, LocationName: nameOrNil(location), MemberOf: nameOrNil(parent), MemberOfWrite: everything}, all, all, all)
	r.must(err)
	r.ids[name] = s.ID
}

func (r *placeRig) component(name, location, parent, system string) {
	r.t.Helper()
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, LocationName: nameOrNil(location), ParentName: nameOrNil(parent), SystemName: nameOrNil(system)}, all, all, all, all, all)
	r.must(err)
	r.ids[name] = c.ID
}

// Every row a move brings along counts, one at a time: the caller holds a
// right over all that moves but one.
func TestAMoveCountsEverythingThatComesAlong(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.system("wing", "here-b", "")
	// closet is inside wing and stays where it is when wing moves: a membership
	// brings nothing along (ADR-4588), so no right over it is asked.
	r.system("closet", "here-b", "wing")
	r.component("amp", "", "", "wing")
	r.component("card", "", "amp", "")
	// Inside amp, with a location of its own: a role on a location reaches it
	// there and not through amp, so it stays where it was and never counts.
	r.component("panel", "here", "amp", "")
	// In a system that moves and placed elsewhere: a role on where the system
	// goes will reach it (ADR-4464).
	r.component("desk", "here", "", "wing")
	r.component("rack", "here-b", "", "")

	name := func(s string) *string { return &s }
	system := func(ctx context.Context) error {
		_, err := r.gw.MoveSystem(ctx, "", "wing", storage.SystemMove{LocationName: name("there-b")}, all, all, all)
		return err
	}
	building := func(ctx context.Context) error {
		_, err := r.gw.MoveLocation(ctx, "", "here-b", storage.LocationMove{ParentName: name("there")}, all, all)
		return err
	}
	component := func(ctx context.Context) error {
		_, err := r.gw.MoveComponent(ctx, "", "amp", storage.ComponentMove{LocationName: name("there-b")}, all, all, all)
		return err
	}
	without := func(ids []string, drop string) []string {
		var out []string
		for _, n := range ids {
			if n != drop {
				out = append(out, r.ids[n])
			}
		}
		return out
	}
	for _, c := range []struct {
		name                           string
		move                           func(context.Context) error
		locations, systems, components []string
	}{
		{"a system to a location", system, nil, []string{"wing"}, []string{"amp", "card", "desk"}},
		{"a component to a location", component, nil, nil, []string{"amp", "card"}},
		{"a location to another", building, []string{"here-b"}, []string{"wing", "closet"}, []string{"rack", "amp", "card", "desk"}},
	} {
		there := []string{r.ids["there"]}
		for _, missing := range append(append(append([]string{""}, c.locations...), c.systems...), c.components...) {
			ctx := withRights(r.ctx, scope.Rights{
				Locations:  []scope.Set{{IDs: there, SelfIDs: without(c.locations, missing)}},
				Systems:    []scope.Set{{LocationIDs: there, SelfIDs: without(c.systems, missing)}},
				Components: []scope.Set{{LocationIDs: there, SelfIDs: without(c.components, missing)}},
			})
			if missing == "" {
				continue // every row held: the move is made below, last
			}
			if err := c.move(ctx); !errors.Is(err, storage.ErrPlaceRights) {
				t.Errorf("%s, holding all but %s: %v, want ErrPlaceRights", c.name, missing, err)
			}
		}
	}
	for _, c := range []func(context.Context) error{component, system, building} {
		ctx := withRights(r.ctx, scope.Rights{
			Locations:  []scope.Set{{IDs: []string{r.ids["there"]}, SelfIDs: without([]string{"here-b"}, "")}},
			Systems:    []scope.Set{{LocationIDs: []string{r.ids["there"]}, SelfIDs: without([]string{"wing", "closet"}, "")}},
			Components: []scope.Set{{LocationIDs: []string{r.ids["there"]}, SelfIDs: without([]string{"amp", "card", "desk", "rack"}, "")}},
		})
		r.must(c(ctx))
	}
}

// A write that changes a place and does not say whose it is fails, unless it is
// given everything.
func TestAMoveWithNoRightsToCompareFails(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.component("amp", "", "", "")
	here, narrow := "here", scope.Set{SelfIDs: []string{r.ids["amp"]}}
	if _, err := r.gw.MoveComponent(r.ctx, "", "amp", storage.ComponentMove{LocationName: &here}, narrow, narrow, all); !errors.Is(err, storage.ErrScopeWiring) {
		t.Errorf("a narrow move with no rights on its context: %v, want ErrScopeWiring", err)
	}
	_, err := r.gw.MoveComponent(r.ctx, "", "amp", storage.ComponentMove{LocationName: &here}, all, all, all)
	r.must(err)
}

// A component joins a system while the system moves, both by one caller, who
// holds a right where the system goes. Each write alone would find nothing to
// refuse; one waits for the other, and the second is refused.
func TestAJoinAndAMoveAtOnceAreJudgedOneAfterTheOther(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.system("room", "", "")
	r.component("amp", "", "", "")
	rights := over(r.ids["there"])
	rights.Systems = nil // the system itself adds nothing: only amp can
	ctx, cancel := context.WithTimeout(withRights(r.ctx, rights), 60*time.Second)
	defer cancel()

	hold, err := r.conn.Begin(ctx)
	r.must(err)
	defer func() { _ = hold.Rollback(context.WithoutCancel(ctx)) }()
	// The join waits here after it has read what amp is within reach of.
	_, err = hold.Exec(ctx, `lock table membership_relationship in share mode`)
	r.must(err)
	joined, moved := make(chan error, 1), make(chan error, 1)
	go func() { joined <- r.gw.AddMember(ctx, "", "room", "amp", all, all, all, all) }()
	watch := connectDSN(t, r.dsn)
	waitersReach(t, ctx, watch, 1)
	there := "there"
	go func() {
		_, err := r.gw.MoveSystem(ctx, "", "room", storage.SystemMove{LocationName: &there}, all, all, all)
		moved <- err
	}()
	waitersReach(t, ctx, watch, 2)
	r.must(hold.Rollback(ctx))
	if err := <-joined; err != nil {
		t.Errorf("the join: %v", err)
	}
	if err := <-moved; !errors.Is(err, storage.ErrPlaceRights) {
		t.Errorf("the move after it: %v, want ErrPlaceRights", err)
	}
}

// A caller whose rights are all over everything pays no statement for the
// check, and one with rights on places pays the same few however much moves.
func TestTheMoveCheckCostsNothingToACallerWithEverything(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	r.must(err)
	t.Cleanup(gw.Close)
	moves := func(ctx context.Context, to string) int {
		t.Helper()
		counter.Reset()
		_, err := gw.MoveLocation(ctx, "", "here-b", storage.LocationMove{ParentName: &to}, all, all)
		r.must(err)
		return len(counter.Calls())
	}
	system := moves(r.ctx, "there")
	moves(r.ctx, "here")
	if n := moves(withRights(r.ctx, scope.Rights{MoveComponents: scope.Set{All: true}}), "there"); n != system {
		t.Errorf("a caller with everything sent %d statements, want %d", n, system)
	}
	moves(r.ctx, "here")
	everything := scope.Rights{Locations: []scope.Set{{IDs: []string{r.ids["here"], r.ids["there"]}}}}
	if n := moves(withRights(r.ctx, everything), "there"); n <= system {
		t.Errorf("a caller with rights on places sent %d statements, want more than %d: the count sees no check", n, system)
	}
}

// A building full of components moves to another campus: by a caller with
// everything, who pays nothing for the check, and by one whose rights are held
// on places, a few different ones as two or three grants give.
func TestQueryCostOfMovingALocationFullOfComponents(t *testing.T) {
	t.Parallel()
	for _, places := range []bool{false, true} {
		who := "a grant over everything"
		if places {
			who = "grants on places"
		}
		querycost.Check(t, querycost.Path{
			Name: "move a location full of components, with " + who,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx, gw := context.Background(), db.Gateway(t)
				if err := seed.Run(ctx, gw); err != nil {
					t.Fatal(err)
				}
				at := map[string]string{}
				for _, l := range [][3]string{{"here", "campus", ""}, {"there", "campus", ""}, {"elsewhere", "campus", ""}, {"tower", "building", "here"}} {
					loc, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: l[0], LocationType: l[1], ParentName: nameOrNil(l[2])}, all, all)
					if err != nil {
						t.Fatal(err)
					}
					at[l[0]] = loc.ID
				}
				// Half the components have the building as their location, half
				// get it from their system, ten to a system.
				db.Exec(t, `insert into component (name, product_id, location_id)
					select 'c-' || n, (select id from product limit 1), case when n % 2 = 0 then $2::uuid end from generate_series(1, $1::int) n`, items, at["tower"])
				db.Exec(t, `insert into system (name, location_id) select 's-' || n, $2::uuid from generate_series(0, $1::int / 20) n`, items, at["tower"])
				db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by)
					select s.id, c.id, true, 'hand' from generate_series(1, $1::int, 2) n join component c on c.name = 'c-' || n join system s on s.name = 's-' || (n / 20)`, items)
				db.Exec(t, `analyze`)
				if places {
					var rights scope.Rights
					for _, roots := range [][]string{{at["here"], at["there"]}, {at["here"]}, {at["here"], at["elsewhere"]}, {at["elsewhere"]}} {
						rights.Locations = append(rights.Locations, scope.Set{IDs: roots})
						rights.Systems = append(rights.Systems, scope.Set{LocationIDs: roots})
						rights.Components = append(rights.Components, scope.Set{LocationIDs: roots})
					}
					ctx = withRights(ctx, rights)
				}
				there := "there"
				return func() error {
					_, err := gw.MoveLocation(ctx, "", "tower", storage.LocationMove{ParentName: &there}, all, all)
					return err
				}
			},
			Verify: func(t testing.TB, db *querycost.DB, items int) {
				var parent string
				if err := db.Conn.QueryRow(context.Background(), `select p.name from location l join location p on p.id = l.parent_id where l.name = 'tower'`).Scan(&parent); err != nil || parent != "there" {
					t.Errorf("the building is in %q (%v), want there", parent, err)
				}
			},
		})
	}
}

// What is placed under a location is what the database says is there, one row at
// a time, for every way a component or a system gets its place.
func TestWhatIsPlacedUnderALocationIsWhereEachRowSays(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.system("wing", "here-b", "")
	r.system("closet", "", "wing")
	r.system("annex", "there", "wing")
	r.system("suite", "there", "")
	r.system("adrift", "", "")
	r.component("rack", "here-b", "", "")
	r.component("card", "", "rack", "")
	r.component("card-away", "there", "rack", "")
	r.component("chip", "", "card-away", "")
	r.component("amp", "", "", "closet")
	r.component("amp-card", "", "amp", "")
	r.component("amp-card-member", "", "amp", "wing")
	r.component("card-member", "", "rack", "suite")
	r.component("desk", "there", "", "wing")
	r.component("tv", "", "", "annex")
	r.component("shared", "", "", "suite")
	_, err := r.conn.Exec(r.ctx, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by) values ($1, $2, false, 'hand')`, r.ids["wing"], r.ids["shared"])
	r.must(err)
	r.component("loose", "", "", "adrift")
	for _, at := range []string{"here", "here-b", "there", "there-b"} {
		components, systems, err := storage.PlacedUnder(r.ctx, r.gw, r.ids[at])
		r.must(err)
		for table, got := range map[string][]string{"component": components, "system": systems} {
			rows, err := r.conn.Query(r.ctx, `select id::text from `+table+` where location_within(`+table+`_place(id), $1) order by 1`, r.ids[at])
			r.must(err)
			want, err := pgx.CollectRows(rows, pgx.RowTo[string])
			r.must(err)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%ss under %s: %v, want %v", table, at, got, want)
			}
		}
	}
}

// A small location moves in a fleet that grows: finding what it brings along
// reads what is in it, not the fleet.
func TestQueryCostOfMovingASmallLocationInALargeFleet(t *testing.T) {
	t.Parallel()
	report := querycost.Check(t, querycost.Path{
		Name:  "move a small location in a large fleet",
		Items: 3000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, gw := context.Background(), db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			at := map[string]string{}
			for _, l := range [][3]string{{"here", "campus", ""}, {"there", "campus", ""}, {"tower", "building", "here"}, {"hut", "building", "here"}} {
				loc, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: l[0], LocationType: l[1], ParentName: nameOrNil(l[2])}, all, all)
				if err != nil {
					t.Fatal(err)
				}
				at[l[0]] = loc.ID
			}
			// Ten to a system, half placed by it. The first system is in the hut.
			db.Exec(t, `insert into system (name, location_id) select 's-' || n, case when n = 0 then $3::uuid else $2::uuid end from generate_series(0, $1::int / 10) n`, items, at["tower"], at["hut"])
			db.Exec(t, `insert into component (name, product_id, location_id)
				select 'c-' || n, (select id from product limit 1), case when n % 2 = 0 then s.location_id end from generate_series(1, $1::int) n join system s on s.name = 's-' || (n / 10)`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by)
				select s.id, c.id, true, 'hand' from generate_series(1, $1::int) n join component c on c.name = 'c-' || n join system s on s.name = 's-' || (n / 10)`, items)
			db.Exec(t, `analyze`)
			roots := []string{at["here"], at["there"]}
			ctx = withRights(ctx, scope.Rights{MoveComponents: scope.Set{LocationIDs: roots}})
			there := "there"
			return func() error {
				_, err := gw.MoveLocation(ctx, "", "hut", storage.LocationMove{ParentName: &there}, all, all)
				return err
			}
		},
	})
	pages := func(r querycost.Run) (n int64) {
		for _, c := range r.Costs {
			if strings.Contains(c.SQL, "with recursive sub(id)") {
				n += c.Pages
			}
		}
		return n
	}
	small, large := pages(report.Small), pages(report.Large)
	if small == 0 || large > 2*small {
		t.Errorf("finding what a location brings along reads %d pages in a fleet of %d and %d in one of %d", small, report.Small.Items, large, report.Large.Items)
	}
}

// What changes where something sits takes its locks in the order of Locking.
func TestEveryWriterThatChangesAPlaceTakesItsLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	r.must(err)
	t.Cleanup(gw.Close)
	r.system("room", "here", "")
	r.system("suite", "here", "")
	r.component("amp", "", "", "room")
	_, err = r.gw.SetSystemSlot(r.ctx, "", "system", "suite", storage.SystemSlotSpec{Name: "display"})
	r.must(err)
	there := "there"
	for _, w := range []lockWriter{
		{"slot assign", []int{2, 3, 13}, func() error {
			return gw.AssignSlot(r.ctx, "", "suite", "display", "amp", all, all, all, all)
		}},
		{"a new primary", []int{3}, func() error { return gw.SetPrimaryMember(r.ctx, "", "suite", "amp", all, all, all, all) }},
		{"leave", []int{3}, func() error { return gw.RemoveMember(r.ctx, "", "room", "amp", all, all, all, all) }},
		{"join", []int{3}, func() error { return gw.AddMember(r.ctx, "", "room", "amp", all, all, all, all) }},
		{"system move", []int{3}, func() error {
			_, err := gw.MoveSystem(r.ctx, "", "room", storage.SystemMove{LocationName: &there}, all, all, all)
			return err
		}},
		{"component move", []int{3}, func() error {
			_, err := gw.MoveComponent(r.ctx, "", "amp", storage.ComponentMove{LocationName: &there}, all, all, all)
			return err
		}},
		{"location move", []int{3}, func() error {
			_, err := gw.MoveLocation(r.ctx, "", "here-b", storage.LocationMove{ParentName: &there}, all, all)
			return err
		}},
		{"system delete", []int{2, 3}, func() error { return gw.DeleteSystem(r.ctx, "", "suite", all, all) }},
	} {
		counter.Reset()
		w.holdToOrder(t, counter, gw)
	}
}

// Whether joining its system gives the caller a right is asked of a component
// before it is there (gainsByJoining). The answer is the one its place gives
// once made: reached in the system, and not out of it.
func TestJoiningAsAComponentIsMadeAnswersAsItsPlaceDoes(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.system("suite", "here-b", "")
	r.system("inner", "", "suite")
	r.system("loose", "", "")
	r.component("rack", "there-b", "", "")
	r.component("shelf", "", "rack", "")
	r.component("card", "", "", "suite")
	at := func(kind string) scope.Set {
		return map[string]scope.Set{
			"here":           {LocationIDs: []string{r.ids["here"]}},
			"there":          {LocationIDs: []string{r.ids["there"]}},
			"suite":          {SystemIDs: []string{r.ids["suite"]}},
			"suite, there":   {SystemIDs: []string{r.ids["suite"]}, LocationIDs: []string{r.ids["there-b"]}},
			"loose, rack":    {SystemIDs: []string{r.ids["loose"]}, IDs: []string{r.ids["rack"]}},
			"suite, in rack": {SystemIDs: []string{r.ids["suite"]}, IDs: []string{r.ids["rack"]}, ExcludeRootIDs: []string{r.ids["rack"]}},
			"suite, rack":    {SystemIDs: []string{r.ids["suite"]}, SelfIDs: []string{r.ids["rack"]}},
		}[kind]
	}
	n, refused := 0, 0
	for _, kind := range []string{"here", "there", "suite", "suite, there", "loose, rack", "suite, in rack", "suite, rack"} {
		ctx := withRights(r.ctx, scope.Rights{Components: []scope.Set{at(kind)}})
		for _, place := range [][2]string{{"", ""}, {"here-b", ""}, {"there-b", ""}, {"", "rack"}, {"", "shelf"}, {"", "card"}, {"here-b", "rack"}, {"there-b", "card"}} {
			for _, system := range []string{"suite", "inner", "loose"} {
				create := func(ctx context.Context, name, system string) (string, error) {
					n++
					c, err := r.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: fmt.Sprintf("%s-%d", name, n), LocationName: nameOrNil(place[0]),
						ParentName: nameOrNil(place[1]), SystemName: nameOrNil(system)}, all, all, all, all, all)
					if err != nil {
						return "", err
					}
					return c.ID, nil
				}
				out, err := create(r.ctx, "out", "")
				r.must(err)
				in, err := create(r.ctx, "in", system)
				r.must(err)
				reached, err := r.gw.InScopeIDs(r.ctx, "component", []string{out, in}, at(kind))
				r.must(err)
				_, err = create(ctx, "asks", system)
				if err != nil && !errors.Is(err, storage.ErrPlaceRights) {
					t.Fatal(err)
				}
				if gains := reached[in] && !reached[out]; gains != (err != nil) {
					t.Errorf("a right on %s, a component at %q in %s: it gains %v and the create answers %v", kind, place, system, gains, err)
				}
				if err != nil {
					refused++
				}
			}
		}
	}
	if refused < 20 {
		t.Errorf("only %d creates were refused: the cases no longer try the check", refused)
	}
}

// A batch asks once for all its rows, each in a system of its own.
func TestABatchAsksOnceWhetherItsSystemsGiveARight(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	ctx := withRights(r.ctx, over(r.ids["here"]))
	statements := func(rows int) int {
		specs := make([]storage.ComponentSpec, rows)
		for i := range specs {
			name := fmt.Sprintf("s-%d-%d", rows, i)
			r.system(name, "here-b", "")
			specs[i] = storage.ComponentSpec{Name: "c-" + name, LocationName: nameOrNil("here-b"), SystemName: &name}
		}
		counter := querycount.New()
		gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
		r.must(err)
		defer gw.Close()
		_, err = gw.BatchCreateComponents(ctx, "", specs, all, all, all, all, all, false)
		r.must(err)
		n := 0
		for _, sql := range counter.Statements() {
			if strings.Contains(sql, "as (select id from system where") || strings.Contains(sql, "subx where not is_root") {
				n++
			}
		}
		return n
	}
	if few, many := statements(2), statements(12); few != many || few == 0 {
		t.Errorf("the check ran %d statements for 2 rows and %d for 12", few, many)
	}
}

// A batch takes the placement lock before any row's name lock, as a move does.
// A row that joins a system may come after one that took a name, and a move
// into that location waits on the name with the placement lock held.
func TestABatchTakesThePlacementLockBeforeAnyName(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	r.system("room", "here-b", "")
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	r.must(err)
	t.Cleanup(gw.Close)
	_, err = r.conn.Exec(r.ctx, `
		with d as (insert into driver (name, label, spec) values ('matcher', 'Matcher', '{"provides": [{"match": ["true"]}]}') returning id)
		insert into product (name, label, kind, component_type_id, driver_id)
		select 'matcher', 'Matcher', p.kind, p.component_type_id, d.id from d, product p where p.name = 'generic-device'`)
	r.must(err)
	product, matcher, at, room := "generic-device", "matcher", "here-b", "room"
	for what, second := range map[string]storage.ComponentSpec{
		"joins a system":             {ProductName: &product, LocationName: &at, SystemName: &room},
		"has a product that matches": {ProductName: &matcher, LocationName: &at, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}},
	} {
		counter.Reset()
		_, err = gw.BatchCreateComponents(withRights(r.ctx, over(r.ids["here"])), "",
			[]storage.ComponentSpec{{ProductName: &product, LocationName: &at}, second}, all, all, all, all, all, false)
		r.must(err)
		var locks []string
		for _, c := range counter.Calls() {
			if strings.Contains(c.SQL, advisory) {
				locks = append(locks, fmt.Sprint(c.Args...))
			}
		}
		if len(locks) < 3 || !strings.Contains(locks[0], "label/") || !strings.Contains(locks[1], "placement/write") {
			t.Errorf("a batch whose second row %s takes its locks in the order %q, want the label and the placement lock first", what, locks)
		}
	}
}

// A product may start to match after a batch has read that none of its products
// do. The row that names it then takes the placement lock with a name held, and
// can deadlock with a move. The batch runs again, whole.
func TestABatchRunsAgainWhenItDeadlocksWithAMove(t *testing.T) {
	t.Parallel()
	r := newPlaceRig(t)
	_, err := r.conn.Exec(r.ctx, `
		with d as (insert into driver (name, label, spec) values ('matcher', 'Matcher', '{"provides": [{"match": ["true"]}]}') returning id)
		insert into product (name, label, kind, component_type_id)
		select 'late', 'Late', kind, component_type_id from product where name = 'generic-device'`)
	r.must(err)
	begin := func() pgx.Tx {
		tx, err := connectDSN(t, r.dsn).Begin(r.ctx)
		r.must(err)
		t.Cleanup(func() { _ = tx.Rollback(r.ctx) })
		return tx
	}
	lock := func(tx pgx.Tx, key string) error {
		_, err := tx.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, key)
		return err
	}
	name := "component_name/location/" + r.ids["here-b"]

	// The batch has read its products, and its first row waits for a name.
	first := begin()
	r.must(lock(first, name))
	product, late, at := "generic-device", "late", "here-b"
	done := make(chan error, 1)
	go func() {
		_, err := r.gw.BatchCreateComponents(r.ctx, "", []storage.ComponentSpec{{ProductName: &product, LocationName: &at},
			{ProductName: &late, LocationName: &at, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}}}, all, all, all, all, all, false)
		done <- err
	}()
	waitForLock(t, r.conn, 1, done)
	_, err = r.conn.Exec(r.ctx, `update product set driver_id = (select id from driver where name = 'matcher') where name = 'late'`)
	r.must(err)

	// A move holds the placement lock and wants the name the batch now has. It
	// is the batch that finds the deadlock.
	move := begin()
	_, err = move.Exec(r.ctx, `set local deadlock_timeout = '1min'`)
	r.must(err)
	r.must(lock(move, "label/recompute"))
	r.must(lock(move, "placement/write"))
	r.must(first.Commit(r.ctx))
	waitForLock(t, r.conn, 1, done)
	r.must(lock(move, name))
	r.must(move.Commit(r.ctx))
	if err := <-done; err != nil {
		t.Fatalf("the batch failed: %v", err)
	}
	var n int
	r.must(r.conn.QueryRow(r.ctx, `select count(*) from component where location_id = $1`, r.ids["here-b"]).Scan(&n))
	if n != 2 {
		t.Errorf("the batch made %d components, want 2", n)
	}
}

// unplace clears a system's stored location.
func (r *placeRig) unplace(name string) {
	r.t.Helper()
	mustExec(r.t, r.conn, `update system set location_id = null where name = $1`, name)
}
