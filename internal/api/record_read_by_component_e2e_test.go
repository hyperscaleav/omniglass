package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A service keeps the values it reports for a component under a record, and
// the component's own grant reads them (#3820, ADR-3820 decision 9): when we
// delegate commands and telemetry to a component, access to them is governed
// by the component. A reader of one codec reads what the service reported for
// it, the same as a reader who also holds the service. The same reader sees
// nothing of what the service reported for a second codec, and cannot read
// the service.
func TestAComponentGrantAloneReadsValuesAServiceReportedForItOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t) // meetings-cloud reports 4 for codec-2 under record zr-2
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "codec-3"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "meetings-cloud",
		DownstreamKind: "component", Downstream: "codec-3", Key: "ucc-room-id", Value: "zr-3"},
		storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	if _, err := conn.Exec(r.ctx, `update manages_relationship set created_at = now() - interval '1 hour' where downstream_component_id = $1`, r.componentID(t, "codec-3")); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.manager,
		Key: "participant-count", Instance: roomRecord(t, r.ctx, conn, "zr-3"), Value: 9, Source: "http"}}); err != nil {
		t.Fatal(err)
	}

	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-2-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.codec}})
	withService := userWithGrants(t, r.ctx, r.dsn, "codec-2-and-service", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.codec}, {role: "viewer", scopeKind: "component", scopeID: r.manager}})

	latest := func(tok, component string) string {
		t.Helper()
		var body struct {
			Metrics []struct {
				Name  string          `json:"metric_type_name"`
				Value json.RawMessage `json:"sample_value"`
			} `json:"metrics"`
		}
		if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/"+component+"/metrics", nil, http.StatusOK), &body); err != nil {
			t.Fatal(err)
		}
		for _, m := range body.Metrics {
			if m.Name == "participant-count" {
				return string(m.Value)
			}
		}
		return "missing"
	}
	series := func(tok, component string) []string {
		t.Helper()
		var body struct {
			Samples []struct {
				Value json.RawMessage `json:"value"`
			} `json:"samples"`
		}
		if err := json.Unmarshal(r.c.do(tok, http.MethodGet, "/components/"+component+"/metrics/participant-count/samples?hours=24", nil, http.StatusOK), &body); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range body.Samples {
			out = append(out, string(s.Value))
		}
		return out
	}

	// 1. The component's grant alone reads the values reported for it, as a
	// reader who also holds the service does.
	for who, tok := range map[string]string{"codec-2 alone": codecOnly, "codec-2 and the service": withService, "owner": r.owner} {
		if got := latest(tok, "codec-2"); got != "4" {
			t.Errorf("%s: codec-2's latest participant-count = %s, want 4", who, got)
		}
		if got := series(tok, "codec-2"); len(got) != 1 || got[0] != "4" {
			t.Errorf("%s: codec-2's participant-count series = %v, want [4]", who, got)
		}
	}

	// 2. What the service reported for the codec the reader holds no grant on
	// stays out of every read the reader can make.
	r.c.do(codecOnly, http.MethodGet, "/components/codec-3/metrics", nil, http.StatusNotFound)
	r.c.do(codecOnly, http.MethodGet, "/components/codec-3/metrics/participant-count/samples?hours=24", nil, http.StatusNotFound)
	if got := latest(r.owner, "codec-3"); got != "9" {
		t.Errorf("owner: codec-3's latest participant-count = %s, want 9 (the value must exist for the hidden read to mean anything)", got)
	}

	// 3. The service's own reads stay closed to a reader of the codec.
	r.c.do(codecOnly, http.MethodGet, "/components/meetings-cloud/metrics", nil, http.StatusNotFound)
	r.c.do(codecOnly, http.MethodGet, "/components/meetings-cloud/metrics/participant-count/samples?hours=24", nil, http.StatusNotFound)
	r.c.do(codecOnly, http.MethodGet, "/components/meetings-cloud/reported/values", nil, http.StatusNotFound)
}

// The console asks what deleting a service would take before a person confirms
// it (#3820). The answer counts every component that shows history the
// service keeps, one the caller may not read too, and names none: someone who
// may delete the service, and read nothing else, learns how much goes, not
// whose it is. It is held to the delete's own scope.
func TestAServiceDeletePreviewCountsWithoutNamingOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t) // meetings-cloud keeps values about codec-2
	const path = "/components/meetings-cloud:previewDelete"
	serviceOnly := userWithGrants(t, r.ctx, r.dsn, "service-only", []grant{{role: "admin", scopeKind: "component", scopeID: r.manager}})
	r.c.do(serviceOnly, http.MethodGet, "/components/codec-2", nil, http.StatusNotFound)
	body := string(r.c.do(serviceOnly, http.MethodGet, path, nil, http.StatusOK))
	var got struct {
		Losing int `json:"components_losing_history"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Losing != 1 {
		t.Errorf("deleting meetings-cloud costs %d components their history, want 1, though the caller cannot read it", got.Losing)
	}
	if strings.Contains(body, "codec-2") || strings.Contains(body, r.codec) {
		t.Errorf("the preview names a component the caller cannot read: %s", body)
	}
	// Who may read the service but not delete it is refused, and who may not
	// read it is told nothing of it, as the delete answers them.
	reader := userWithGrants(t, r.ctx, r.dsn, "service-reader", []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
	r.c.do(reader, http.MethodGet, path, nil, http.StatusForbidden)
	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-admin", []grant{{role: "admin", scopeKind: "component", scopeID: r.codec}})
	r.c.do(codecOnly, http.MethodGet, path, nil, http.StatusNotFound)
	// The preview deletes nothing.
	r.c.do(r.owner, http.MethodGet, "/components/meetings-cloud", nil, http.StatusOK)
}
