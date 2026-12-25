package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// TestReachabilitySaysTheSignInWasNotTriedWhileTheTransportIsDown (#4021): a
// sign-in is judged only once the transport answers, so while the transport
// rung is down the read marks the sign-in untried and keeps the last answer and
// its times. The rung is read as the console reads it: the responsive verdict
// where one landed, else the tcp connect. A refusal keeps its own rules: one
// at the transport leaves the sign-in untried, one at the sign-in does not.
// Skipped under -short.
func TestReachabilitySaysTheSignInWasNotTriedWhileTheTransportIsDown(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-3"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	cases := []struct {
		endpoint, transport string
		props               map[string]string
		answer              string
		untried             bool
	}{
		{"up", "https", map[string]string{"endpoint-responsive": "up"}, "yes", false},
		{"down", "https", map[string]string{"endpoint-responsive": "down", "tcp-open": "closed"}, "yes", true},
		{"port-closed", "tcp", map[string]string{"tcp-open": "closed"}, "yes", true},
		{"port-open", "tcp", map[string]string{"tcp-open": "open"}, "yes", false},
		// The verdict of the protocol wins over the connect, as on the console.
		{"held", "tcp", map[string]string{"endpoint-responsive": "up", "tcp-open": "closed"}, "yes", false},
		{"unmeasured", "tcp", nil, "yes", false},
		{"refused-down", "https", map[string]string{"endpoint-responsive": "down"}, "no", true},
		{"silent", "snmp", map[string]string{"endpoint-responsive": "down", "endpoint-responsive-reason": "timeout"}, "yes", true},
		{"closed", "udp", map[string]string{"endpoint-responsive": "down", "endpoint-responsive-reason": "refused"}, "yes", true},
		{"gate-transport", "ssh", map[string]string{"endpoint-responsive": "up", "endpoint-rejection": "responsive host-key " + "9f86d081"}, "yes", true},
		{"gate-signin", "https", map[string]string{"endpoint-responsive": "down", "endpoint-rejection": "authenticated auth " + "9f86d081"}, "no", false},
	}
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	var props []storage.PropertySampleWrite
	for _, c := range cases {
		if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, params) values
			($1, $2, (select id from component where name = 'panel-3'), '{"target":"127.60.0.9:80"}'::jsonb)`, c.endpoint, c.transport); err != nil {
			t.Fatalf("insert endpoint %s: %v", c.endpoint, err)
		}
		prop := func(key, value string) {
			props = append(props, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "panel-3", Key: key, Instance: c.endpoint, Value: value, Source: c.endpoint, TS: at})
		}
		prop("endpoint-authenticated", c.answer)
		for k, v := range c.props {
			prop(k, v)
		}
	}
	if err := insertProperties(ctx, gw, props); err != nil {
		t.Fatalf("insert samples: %v", err)
	}

	// The last run that delivered each answer (the ingest's stamp, written
	// here as it would land).
	given := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Microsecond)
	if _, err := conn.Exec(ctx, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		select e.component, pt.id, e.name, 'observed', e.name, $1
		from endpoint e, property_type pt, component c
		where c.name = 'panel-3' and e.component = c.id and pt.name = 'endpoint-authenticated'`, given); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	out := c.do(ownerTok, http.MethodGet, "/components/panel-3/reachability", nil, http.StatusOK)
	var r struct {
		Endpoints []struct {
			Endpoint      string `json:"endpoint"`
			Authenticated *struct {
				Value      string     `json:"value"`
				TS         time.Time  `json:"ts"`
				ObservedAt *time.Time `json:"observed_at"`
				Untried    bool       `json:"untried"`
			} `json:"authenticated"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("decode: %v", err)
	}
	seen := 0
	for _, e := range r.Endpoints {
		for _, want := range cases {
			if e.Endpoint != want.endpoint {
				continue
			}
			seen++
			a := e.Authenticated
			if a == nil {
				t.Errorf("%s serves no authenticated reading", want.endpoint)
				continue
			}
			if a.Untried != want.untried || a.Value != want.answer || !a.TS.Equal(at) {
				t.Errorf("%s authenticated = %+v, want untried=%v keeping %q at %s", want.endpoint, *a, want.untried, want.answer, at)
			}
			// Under a refusal of the sign-in nothing signs in, so a later run's
			// stamp is no new answer: ts alone says when it was given.
			if want.endpoint == "gate-signin" {
				if a.ObservedAt != nil {
					t.Errorf("%s authenticated observed_at = %v, want none while the refusal holds", want.endpoint, a.ObservedAt)
				}
			} else if a.ObservedAt == nil || !a.ObservedAt.Equal(given) {
				t.Errorf("%s authenticated observed_at = %v, want when the answer was last given %s", want.endpoint, a.ObservedAt, given)
			}
		}
	}
	if seen != len(cases) {
		t.Fatalf("read %d of the %d endpoints: %s", seen, len(cases), out)
	}
}
