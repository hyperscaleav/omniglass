package storage_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// auditInputs is the inputs and secrets the newest audit row of a verb on the
// endpoint keeps after the write.
func (f *pickFixture) auditInputs(verb string, ep *storage.Endpoint) (inputs map[string]string, image string) {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = conn.Close(f.ctx) }()
	if err := conn.QueryRow(f.ctx, `select new::text from audit_log where verb = $1 and resource_id = $2 order by ts desc limit 1`, verb, ep.ID).Scan(&image); err != nil {
		f.t.Fatal(err)
	}
	var got struct{ Inputs map[string]string }
	if err := json.Unmarshal([]byte(image), &got); err != nil {
		f.t.Fatal(err)
	}
	return got.Inputs, image
}

// shown is the endpoint's community input as a read shows it, and its secret's
// state, read both by the list and by the endpoint's own read.
func (f *pickFixture) shown(ep *storage.Endpoint) (name string, secrets []storage.EndpointSecret) {
	f.t.Helper()
	one, err := f.gw.GetEndpoint(f.ctx, ep.ID, all)
	if err != nil {
		f.t.Fatal(err)
	}
	list, err := f.gw.ListEndpoints(f.ctx, all)
	if err != nil {
		f.t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(e storage.Endpoint) bool { return e.ID == ep.ID })
	if i < 0 {
		f.t.Fatal("the list leaves the endpoint out")
	}
	if !reflect.DeepEqual(list[i].Secrets, one.Secrets) || string(list[i].ShownInputs()) != string(one.ShownInputs()) {
		f.t.Errorf("the list shows %+v %s, the endpoint's own read %+v %s", list[i].Secrets, list[i].ShownInputs(), one.Secrets, one.ShownInputs())
	}
	var in map[string]string
	if err := json.Unmarshal(one.ShownInputs(), &in); err != nil {
		f.t.Fatal(err)
	}
	return in["community"], one.Secrets
}

// A read shows the secret's name, never its id, and says when the endpoint
// cannot use it: deleted, no longer applying, or stored by name.
func TestAnEndpointReadNamesItsSecret(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	want := func(what, name string, s storage.EndpointSecret, ep *storage.Endpoint) {
		t.Helper()
		got, secrets := f.shown(ep)
		if got != name || len(secrets) != 1 || secrets[0] != s {
			t.Errorf("%s: the input shows %q and the secrets are %+v, want %q and %+v", what, got, secrets, name, s)
		}
	}
	id := f.secret("location", "r1")
	ep := f.mustAttach("comm", everySecret)
	ready := storage.EndpointSecret{Input: "community", Name: "comm", State: storage.EndpointSecretReady, ID: id}
	if len(ep.Secrets) != 1 || ep.Secrets[0] != ready {
		t.Errorf("the create answers %+v, want %+v", ep.Secrets, ready)
	}
	want("attached", "comm", ready, ep)
	f.secret("component", "panel")
	want("with another of the name", "comm", ready, ep)

	// The audit row keeps what a person reads, with the id beside the name.
	if in, image := f.auditInputs("create", ep); in["community"] != "comm" || !strings.Contains(image, id) {
		t.Errorf("the audit row keeps %v in %s, want the name in the inputs and the id %s", in, image, id)
	}

	room := "r2"
	if _, err := f.gw.MoveComponent(f.ctx, "", f.ids["panel"], storage.ComponentMove{LocationName: &room, ParentName: strptr(""), Secrets: everySecret}, all, all, all); err != nil {
		t.Fatal(err)
	}
	want("moved away", "", storage.EndpointSecret{Input: "community", Name: "comm", State: storage.EndpointSecretNotApplying, ID: id}, ep)

	if err := f.gw.DeleteSecret(f.ctx, "", id, all, all, true, true); err != nil {
		t.Fatal(err)
	}
	want("deleted", "", storage.EndpointSecret{Input: "community", State: storage.EndpointSecretDeleted, ID: id}, ep)

	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(f.ctx) }()
	if named, err := f.gw.StoredEndpointSecretsByName(f.ctx); err != nil || len(named) != 0 {
		t.Errorf("endpoints holding a secret by name: %+v, %v, want none", named, err)
	}
	if _, err := conn.Exec(f.ctx, `update endpoint set inputs = inputs || '{"community": "comm"}' where id = $1`, ep.ID); err != nil {
		t.Fatal(err)
	}
	want("stored by name", "", storage.EndpointSecret{Input: "community", Name: "comm", State: storage.EndpointSecretPickAgain}, ep)
	named, err := f.gw.StoredEndpointSecretsByName(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if wantNamed := []storage.EndpointSecretByName{{Endpoint: "panel/snmp", Input: "community", Name: "comm"}}; !reflect.DeepEqual(named, wantNamed) {
		t.Errorf("endpoints holding a secret by name: %+v, want %+v", named, wantNamed)
	}
}
