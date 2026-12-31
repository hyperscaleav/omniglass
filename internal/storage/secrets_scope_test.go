package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestListSecretsScopeInjection pins the directory's per-row scope semantics
// across the owner arc, the behavior #458's scope-injecting rewrite must
// preserve exactly: a location-rooted read sees the location-owned secrets in
// its subtree and nothing in a sibling subtree; scope roots match only their
// own tier's tree (a location root does not reach a component-owned secret,
// the deliberate own-tier thin cut); a platform secret appears only to the all
// scope; a self root sees exactly its own row; and the admin-sensitive drop
// composes with scope instead of replacing it.
func TestListSecretsScopeInjection(t *testing.T) {
	t.Parallel()
	gw, _ := secretGateway(t)
	ctx := context.Background()
	all := scope.Set{All: true}

	// Location forest: campus > bldg > room, and a sibling annex under campus.
	mustLoc(t, gw, "campus", "campus", nil)
	mustLoc(t, gw, "bldg", "building", strptr("campus"))
	mustLoc(t, gw, "room", "room", strptr("bldg"))
	mustLoc(t, gw, "annex", "building", strptr("campus"))
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{
		Name: "codec-1", LocationName: strptr("room"),
	}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("component: %v", err)
	}

	mk := func(name, ownerKind string, ownerName *string, adminSensitive bool) {
		t.Helper()
		spec := storage.SecretSpec{
			Name: name, SecretType: "snmp-community", OwnerKind: ownerKind, OwnerName: ownerName,
			Fields: map[string]string{"community": "x"},
		}
		if adminSensitive {
			v := true
			spec.AdminSensitive = &v
		}
		if _, err := gw.CreateSecret(ctx, "", spec, all, scope.Set{All: true}); err != nil {
			t.Fatalf("secret %s: %v", name, err)
		}
	}
	mk("in-room", "location", strptr("room"), false)
	mk("in-annex", "location", strptr("annex"), false)
	mk("on-codec", "component", strptr("codec-1"), false)
	mk("room-admin", "location", strptr("room"), true)
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
		Name: "install-wide", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "x"},
	}, all, scope.Set{All: true}); err != nil {
		t.Fatalf("platform secret: %v", err)
	}

	bldg := mustLocID(t, gw, "bldg")
	names := func(set, admin scope.Set) map[string]bool {
		t.Helper()
		got, err := gw.ListSecrets(ctx, set, admin)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		out := map[string]bool{}
		for _, s := range got {
			out[s.Name] = true
		}
		return out
	}

	// A bldg-rooted read: the room location secrets, nothing in annex, no
	// component owner (own-tier), no platform row without all.
	got := names(scope.Set{IDs: []string{bldg}}, scope.Set{All: true})
	if !got["in-room"] || !got["room-admin"] || got["in-annex"] || got["on-codec"] || got["install-wide"] {
		t.Errorf("bldg-rooted list = %v, want in-room+room-admin only", got)
	}

	// The same read without the admin tier drops the admin-sensitive row.
	got = names(scope.Set{IDs: []string{bldg}}, scope.Set{})
	if !got["in-room"] || got["room-admin"] {
		t.Errorf("bldg-rooted non-admin list = %v, want in-room without room-admin", got)
	}

	// The two scopes are separate: an admin tier held over another place, or over
	// a component, does not open the room's admin-sensitive row, and one held over
	// the room or anything above it does (#4501).
	for _, tc := range []struct {
		name  string
		admin scope.Set
		want  bool
	}{
		{"the annex", scope.Set{IDs: []string{mustLocID(t, gw, "annex")}}, false},
		{"the codec", scope.Set{IDs: []string{comp.ID}}, false},
		{"the room", scope.Set{IDs: []string{mustLocID(t, gw, "room")}}, true},
		{"the room alone", scope.Set{SelfIDs: []string{mustLocID(t, gw, "room")}}, true},
		{"the campus", scope.Set{IDs: []string{mustLocID(t, gw, "campus")}}, true},
	} {
		for _, read := range []scope.Set{all, {IDs: []string{bldg}}} {
			if got := names(read, tc.admin); !got["in-room"] || got["room-admin"] != tc.want {
				t.Errorf("list with the admin tier over %s, read %+v = %v, want room-admin %v", tc.name, read, got, tc.want)
			}
		}
	}

	// A component-tier root reaches the component-owned secret and nothing else.
	got = names(scope.Set{IDs: []string{comp.ID}}, scope.Set{All: true})
	if !got["on-codec"] || len(got) != 1 {
		t.Errorf("component-rooted list = %v, want on-codec only", got)
	}

	// A self root sees exactly its own row, not the subtree below it.
	campus := mustLocID(t, gw, "campus")
	roomID := mustLocID(t, gw, "room")
	got = names(scope.Set{SelfIDs: []string{roomID}}, scope.Set{All: true})
	if !got["in-room"] || got["in-annex"] || got["install-wide"] {
		t.Errorf("self(room) list = %v, want in-room only among locations", got)
	}

	// subtree_excl_root: campus excluded as a root still admits its descendants.
	got = names(scope.Set{IDs: []string{campus}, ExcludeRootIDs: []string{campus}}, scope.Set{All: true})
	if !got["in-room"] || !got["in-annex"] || got["install-wide"] {
		t.Errorf("excl-root(campus) list = %v, want both location rows, no platform", got)
	}

	// The all scope sees everything.
	got = names(all, scope.Set{All: true})
	for _, want := range []string{"in-room", "in-annex", "on-codec", "room-admin", "install-wide"} {
		if !got[want] {
			t.Errorf("all list missing %s (got %v)", want, got)
		}
	}
}

// mustLocID resolves a location name to its id through the gateway read.
func mustLocID(t *testing.T, gw storage.Gateway, name string) string {
	t.Helper()
	loc, err := gw.GetLocation(context.Background(), name, scope.Set{All: true})
	if err != nil {
		t.Fatalf("get location %s: %v", name, err)
	}
	return loc.ID
}
