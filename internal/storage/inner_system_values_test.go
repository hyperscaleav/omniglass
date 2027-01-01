package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system made inside another with no location of its own is given the outer
// system's, written on it (#4569), so moving the outer one leaves it where it is.
func TestASystemMadeInsideAnotherTakesItsLocation(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	outer := "hq-huddle"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "signage", MemberOf: &outer, MemberOfWrite: everything}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	at := func() string {
		return scalar(t, f.conn, `select coalesce(l.name, '-') from system s left join location l on l.id = s.location_id where s.name = 'signage'`)
	}
	if got := at(); got != "hq-r1" {
		t.Errorf("made inside a system at hq-r1, it is at %s", got)
	}
	elsewhere := "hq-b1"
	if _, err := f.gw.MoveSystem(ctx, "", outer, storage.SystemMove{LocationName: &elsewhere}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := at(); got != "hq-r1" {
		t.Errorf("after the outer system moved, the inner one is at %s", got)
	}
}
