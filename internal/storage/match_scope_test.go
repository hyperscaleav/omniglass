package storage_test

import (
	"errors"
	"strings"
	"testing"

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
