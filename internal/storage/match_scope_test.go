package storage_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Giving a service more to match takes update over what is added, on every
// path that can do it (#3760). Each is tried with the write's own permission
// everywhere and only the update scopes short.
func TestWideningWhatAServiceMatchesTakesUpdate(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.product("plain", strings.ReplaceAll(strings.ReplaceAll(matchingSpec, `, "match": [
			"record[\"serial-number\"] == component[\"serial-number\"]",
			"record[\"mac-address\"] == component[\"mac-address\"]"]`, ""), `, "match": [
			"any(members, #[\"ucc-room-id\"] == record[\"ucc-room-id\"])"]`, ""))
	r.location("north", "")
	r.location("north-b1", "north")
	r.location("south", "")
	at := func(locations ...string) scope.Set {
		var s scope.Set
		for _, l := range locations {
			s.LocationIDs = append(s.LocationIDs, r.ids[l])
		}
		return s
	}
	create := func(name, product, location, parent string, use storage.MatchUse) error {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &product, LocationName: ptrOr(location),
			ParentName: ptrOr(parent), Match: use}, all, all, all, all, all)
		if err == nil {
			r.ids[name] = c.ID
		}
		return err
	}
	move := func(name string, location, parent *string, use storage.MatchUse) error {
		_, err := r.gw.MoveComponent(r.ctx, "", name, storage.ComponentMove{LocationName: location, ParentName: parent, Match: use}, all, all, all)
		return err
	}
	// refused checks the 403's words too: what is missing, and where.
	refused := func(what string, err error, says ...string) {
		t.Helper()
		if !errors.Is(err, storage.ErrMatchScopeForbidden) {
			t.Errorf("%s: %v, want refused", what, err)
			return
		}
		for _, s := range says {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("%s: %q does not say %q", what, err, s)
			}
		}
	}
	allowed := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v, want allowed", what, err)
		}
	}
	north, south, b1, nowhere := "north", "south", "north-b1", ""
	northern := storage.MatchUse{ComponentUpdate: at("north"), SystemUpdate: at("north")}

	// Create.
	refused("create with no update", create("svc", "platform", "north", "", storage.MatchUse{}), "component:update and system:update", "its new location")
	refused("create with components alone", create("svc", "platform", "north", "", storage.MatchUse{ComponentUpdate: all}), "needs system:update there")
	refused("create with systems alone", create("svc", "platform", "north", "", storage.MatchUse{SystemUpdate: all}), "needs component:update there")
	refused("create above the caller's location", create("svc", "platform", "north", "", storage.MatchUse{ComponentUpdate: at("north-b1"), SystemUpdate: at("north-b1")}))
	refused("create with no location", create("svc", "platform", "", "", northern), "the whole fleet")
	refused("create with one end everywhere", create("svc", "platform", "", "", storage.MatchUse{ComponentUpdate: all, SystemUpdate: at("north")}), "needs system:update there")
	allowed("create where the caller may update", create("svc", "platform", "north-b1", "", northern))
	allowed("create a service with no match lines", create("plain", "plain", "north", "", storage.MatchUse{}))
	if n := r.count(`select count(*) from component where name = 'svc'`); n != 1 {
		t.Fatalf("%d services made, want the one allowed", n)
	}

	// Move.
	refused("move out of the caller's location", move("svc", &south, nil, northern), "component:update and system:update")
	refused("clear its location", move("svc", &nowhere, nil, northern), "the whole fleet")
	refused("move up with nothing", move("svc", &north, nil, storage.MatchUse{}))
	allowed("move up inside the caller's location", move("svc", &north, nil, northern))
	allowed("move down, which only narrows", move("svc", &b1, nil, storage.MatchUse{}))
	allowed("move a service with no match lines", move("plain", &south, nil, storage.MatchUse{}))
	allowed("clear its location with update everywhere", move("svc", &nowhere, nil, anyMatch))
	allowed("from everywhere to one location", move("svc", &south, nil, storage.MatchUse{}))

	// A component that holds a service moves the service's scope with it.
	r.at("rack", "", "north-b1")
	allowed("create inside a rack", create("racked", "platform", "", "rack", northern))
	rack := "rack"
	refused("move the rack", move("rack", &south, nil, storage.MatchUse{}))
	allowed("clear the rack's location, which leaves it nothing to match", move("rack", &nowhere, nil, storage.MatchUse{}))
	allowed("move the rack with update there", move("rack", &north, nil, northern))
	r.at("other-rack", "", "south")
	other := "other-rack"
	refused("to another rack", move("racked", nil, &other, northern))
	refused("out of any rack", move("racked", nil, &nowhere, northern), "the whole fleet")
	allowed("back to its own rack", move("racked", nil, &rack, storage.MatchUse{}))
	r.at("adrift", "", "")
	adrift := "adrift"
	allowed("into a rack with no location, which matches nothing", move("racked", nil, &adrift, storage.MatchUse{}))
	refused("giving that rack a location", move("adrift", &north, nil, storage.MatchUse{}))

	// Product.
	r.at("box", "", "north")
	give := func(name, product string, use storage.MatchUse) error {
		_, err := r.gw.UpdateComponent(r.ctx, "", name, storage.ComponentPatch{ProductName: &product, Match: use}, all, all)
		return err
	}
	refused("give it a product that matches", give("box", "platform", storage.MatchUse{}), "component:update and system:update")
	refused("give one with no location such a product", give("adrift", "platform", northern), "the whole fleet")
	allowed("give it a product that does not", give("box", "plain", storage.MatchUse{}))
	allowed("give it one that matches, with update there", give("box", "platform", northern))
	allowed("give it the same product again", give("box", "platform", storage.MatchUse{}))

	// A refused write leaves nothing behind, and the batch create is held to
	// the same line.
	product := "platform"
	_, err := r.gw.BatchCreateComponents(r.ctx, "", []storage.ComponentSpec{{Name: "one", ProductName: &product, LocationName: &north, Match: northern},
		{Name: "two", ProductName: &product, LocationName: &south, Match: northern}}, all, all, all, all, all, false)
	refused("one of a batch", err)
	if n := r.count(`select count(*) from component where name in ('one', 'two')`); n != 0 {
		t.Errorf("a refused batch made %d components", n)
	}
	if n := r.count(`select count(*) from component c join location l on l.id = c.location_id where c.name = 'rack' and l.name = 'north'`); n != 1 {
		t.Error("a refused move moved the rack")
	}
}

// Moving a location under a service's location, or moving a system there with
// the components in it that have no location of their own, gives the service
// more to match: it takes component:update and system:update over what comes
// in.
func TestMovingALocationOrSystemUnderAServiceTakesUpdate(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.location("south", "")
	r.location("south-b1", "south")
	r.location("south-b2", "south")
	r.location("east", "")
	r.at("cloud", "platform", "north")
	r.at("victim", "", "south-b1")
	r.at("floating", "", "")
	r.system("room", "south-b2", "floating")
	r.says("victim", "serial-number", "SN1")
	r.says("floating", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.matchAndApprove()
	at := func(locations ...string) scope.Set {
		var s scope.Set
		for _, l := range locations {
			s.LocationIDs = append(s.LocationIDs, r.ids[l])
		}
		return s
	}
	north := "north"
	moveLocation := func(name, parent string, use storage.MatchUse) error {
		_, err := r.gw.MoveLocation(r.ctx, "", name, storage.LocationMove{ParentName: &parent, Match: use}, all, all)
		return err
	}
	moveSystem := func(name, location string, use storage.MatchUse) error {
		_, err := r.gw.MoveSystem(r.ctx, "", name, storage.SystemMove{LocationName: &location, Match: use}, all, all, all)
		return err
	}
	if err := moveLocation("south-b1", north, storage.MatchUse{}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("a location moved under the service with no update: %v, want refused", err)
	}
	if err := moveLocation("south-b1", north, storage.MatchUse{ComponentUpdate: at("south"), SystemUpdate: at("north")}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("a location moved with no system update over it: %v, want refused", err)
	}
	if err := moveSystem("room", north, storage.MatchUse{}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("a system moved under the service with no update: %v, want refused", err)
	}
	r.matchAndApprove()
	r.wantLink("after the refused moves", "cloud", "d1", "")
	r.wantLink("after the refused moves", "cloud", "d2", "")
	// Out of a service's reach, or with update over what comes in, it may.
	if err := moveLocation("south-b2", "east", storage.MatchUse{}); err != nil {
		t.Errorf("a move no service reaches: %v", err)
	}
	if err := moveLocation("south-b1", north, anyMatch); err != nil {
		t.Errorf("a location move with update: %v", err)
	}
	if err := moveSystem("room", north, storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}); err != nil {
		t.Errorf("a system move with update: %v", err)
	}
	r.matchAndApprove()
	r.wantLink("after the allowed moves", "cloud", "d1", "victim by proposal")
	r.wantLink("after the allowed moves", "cloud", "d2", "floating by proposal")
}

// Giving a driver match lines, changing them, or giving a product a driver
// that matches, lets each of its services match where it is: it takes
// component:update and system:update over all of that.
func TestADriversMatchLinesTakeUpdateWhereItsServicesAre(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	plain := strings.ReplaceAll(strings.ReplaceAll(matchingSpec, `, "match": [
			"record[\"serial-number\"] == component[\"serial-number\"]",
			"record[\"mac-address\"] == component[\"mac-address\"]"]`, ""), `, "match": [
			"any(members, #[\"ucc-room-id\"] == record[\"ucc-room-id\"])"]`, "")
	r.product("plain", plain)
	r.location("north", "")
	r.at("cloud", "plain", "north")
	northern := storage.MatchUse{ComponentUpdate: scope.Set{LocationIDs: []string{r.ids["north"]}}, SystemUpdate: scope.Set{LocationIDs: []string{r.ids["north"]}}}
	driverID := func(name string) string {
		var id string
		r.must(r.conn.QueryRow(r.ctx, `select id::text from driver where name = $1`, name).Scan(&id))
		return id
	}
	edit := func(spec string, use storage.MatchUse) error {
		_, err := r.gw.UpdateDriver(r.ctx, "", driverID("plain"), storage.DriverPatch{Spec: []byte(spec), Match: use})
		return err
	}
	if err := edit(matchingSpec, storage.MatchUse{}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("match lines with no update: %v, want refused", err)
	}
	if err := edit(matchingSpec, northern); err != nil {
		t.Errorf("match lines with update where its service is: %v", err)
	}
	changed := strings.Replace(matchingSpec, `"record[\"mac-address\"] == component[\"mac-address\"]"`, `"record[\"ucc-room-id\"] == component[\"ucc-room-id\"]"`, 1)
	if err := edit(changed, storage.MatchUse{}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("changed match lines with no update: %v, want refused", err)
	}
	if err := edit(changed, anyMatch); err != nil {
		t.Errorf("changed match lines with update everywhere: %v", err)
	}
	// A product given a driver that matches.
	r.product("plain-2", plain)
	r.at("cloud-2", "plain-2", "")
	product := func(name string) string {
		var id string
		r.must(r.conn.QueryRow(r.ctx, `select id::text from product where name = $1`, name).Scan(&id))
		return id
	}
	to := driverID("platform")
	if _, err := r.gw.UpdateProduct(r.ctx, "", product("plain-2"), storage.ProductPatch{DriverID: &to, Match: northern}); !errors.Is(err, storage.ErrMatchScopeForbidden) {
		t.Errorf("a top-level service's product given a matching driver with update at one location: %v, want refused", err)
	}
	if _, err := r.gw.UpdateProduct(r.ctx, "", product("plain-2"), storage.ProductPatch{DriverID: &to, Match: anyMatch}); err != nil {
		t.Errorf("with update everywhere: %v", err)
	}
}

// A driver edit that gives its services match lines waits for a move of one of
// those services, so it judges where the service ends up, not where it was
// (#3760). The move runs first with no update anywhere: its service matches
// nothing yet, so it asks for none. It is held open after it has moved, and
// the driver edit, with update only where the service started, runs into it
// and must wait there.
// Without one lock between them the edit reads the old location and passes,
// and the service matches where nobody holds update.
func TestADriverEditWaitsForAMoveOfItsService(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	plain := strings.ReplaceAll(strings.ReplaceAll(matchingSpec, `, "match": [
			"record[\"serial-number\"] == component[\"serial-number\"]",
			"record[\"mac-address\"] == component[\"mac-address\"]"]`, ""), `, "match": [
			"any(members, #[\"ucc-room-id\"] == record[\"ucc-room-id\"])"]`, "")
	r.product("plain", plain)
	r.location("north", "")
	r.location("south", "")
	r.at("cloud", "plain", "north")
	northern := storage.MatchUse{ComponentUpdate: scope.Set{LocationIDs: []string{r.ids["north"]}}, SystemUpdate: scope.Set{LocationIDs: []string{r.ids["north"]}}}
	var driver string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from driver where name = 'plain'`).Scan(&driver))

	// The first placement guard to run, the move's, holds there until released.
	reached, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free() // a failed check below must not leave the held move open
	var calls atomic.Int32
	r.gw.SetPlacementHook(func() {
		if calls.Add(1) == 1 {
			close(reached)
			<-release
		}
	})

	var moveErr, editErr error
	moveDone := make(chan struct{})
	go func() {
		defer close(moveDone)
		south := "south"
		_, moveErr = r.gw.MoveComponent(r.ctx, "", "cloud", storage.ComponentMove{LocationName: &south}, all, all, all)
	}()
	<-reached // the move holds its uncommitted new location

	editDone := make(chan struct{})
	go func() {
		defer close(editDone)
		_, editErr = r.gw.UpdateDriver(r.ctx, "", driver, storage.DriverPatch{Spec: []byte(matchingSpec), Match: northern})
	}()
	// The edit must be seen waiting on the lock the move holds, not merely be
	// slow: Postgres shows it as an advisory lock not yet granted.
	for deadline := time.Now().Add(30 * time.Second); ; {
		select {
		case <-editDone:
			t.Fatalf("the driver edit finished while the move was still open (err %v): the two writes do not serialize", editErr)
		default:
		}
		if r.count(`select count(*) from pg_locks where locktype = 'advisory' and not granted
			and database = (select oid from pg_database where datname = current_database())`) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the driver edit never waited on the move's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	free()
	<-moveDone
	<-editDone

	if moveErr != nil {
		t.Fatalf("the move, first in, failed: %v", moveErr)
	}
	if !errors.Is(editErr, storage.ErrMatchScopeForbidden) {
		t.Fatalf("match lines given to a service just moved out of the caller's reach: err = %v, want refused", editErr)
	}
	if n := r.count(`select count(*) from driver where name = 'plain' and spec @? '$.provides[*].match[*]'`); n != 0 {
		t.Error("the refused edit left the driver with match lines")
	}
}
