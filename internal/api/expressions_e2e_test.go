package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type validateOut struct {
	OK          bool   `json:"ok"`
	Site        string `json:"site"`
	ValueType   string `json:"value_type"`
	ResultType  string `json:"result_type"`
	Diagnostics []struct {
		Line    int    `json:"line"`
		Column  int    `json:"column"`
		Phase   string `json:"phase"`
		Message string `json:"message"`
	} `json:"diagnostics"`
	Bindings []expression.Binding `json:"bindings"`
	Builtins []string             `json:"builtins"`
	Budget   struct {
		Iterations int    `json:"iterations"`
		Memory     int    `json:"memory"`
		Deadline   string `json:"deadline"`
	} `json:"budget"`
}

// TestValidateExpression drives POST /expressions:validate (#958): a source
// is compiled against a registered site's environment (a sample key selects
// the criteria value's type) and answered with positioned diagnostics and
// the site's bindings, builtins and budget, all read from its declaration.
// Gated by rule:read; an unknown site or key is a 422.
func TestValidateExpression(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	viewer := setupAllViewer(t, ctx, dsn, "expr-viewer")
	limited := setupLimitedUser(t, ctx, dsn)

	validate := func(tok string, body map[string]any, status int) validateOut {
		t.Helper()
		var out validateOut
		raw := c.do(tok, http.MethodPost, "/expressions:validate", body, status)
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}

	ok := validate(viewer, map[string]any{"site": "criteria", "source": "value > 80 && instance != \"aux\"", "key": "room-temperature"}, http.StatusOK)
	if !ok.OK || ok.ValueType != "number" || ok.ResultType != "bool" || len(ok.Diagnostics) != 0 {
		t.Fatalf("a good metric criterion: %+v", ok)
	}
	site, _ := rules.LookupSite("criteria")
	num, _ := site.Variant(rules.ValueNumber)
	if !reflect.DeepEqual(ok.Bindings, num.Env.Bindings()) || !reflect.DeepEqual(ok.Builtins, num.Env.Builtins()) ||
		ok.Budget.Iterations != num.Env.Budget().Iterations || ok.Budget.Deadline != num.Env.Budget().Deadline.String() {
		t.Fatalf("bindings %+v builtins %v budget %+v, want the site's own", ok.Bindings, ok.Builtins, ok.Budget)
	}

	bad := validate(viewer, map[string]any{"site": "criteria", "source": "value > 80 &&\n  humidity > 2", "key": "room-temperature"}, http.StatusOK)
	if bad.OK || len(bad.Diagnostics) != 1 || bad.Diagnostics[0].Line != 2 || bad.Diagnostics[0].Column != 3 || bad.Diagnostics[0].Phase != "type" {
		t.Fatalf("a bad criterion: %+v, want one type diagnostic at 2:3", bad)
	}

	// A property key selects its value type: text compared to a bool is wrong.
	if err := gw.UpsertPropertyType(ctx, storage.PropertyType{Name: "door-open", DataType: "bool"}); err != nil {
		t.Fatal(err)
	}
	mismatch := validate(viewer, map[string]any{"site": "criteria", "source": `value == "open"`, "key": "door-open"}, http.StatusOK)
	if mismatch.OK || mismatch.ValueType != "bool" || len(mismatch.Diagnostics) != 1 || mismatch.Diagnostics[0].Phase != "type" {
		t.Fatalf("text against a bool key: %+v, want a type diagnostic", mismatch)
	}
	if b := validate(viewer, map[string]any{"site": "criteria", "source": "value", "key": "door-open"}, http.StatusOK); !b.OK {
		t.Fatalf("a bool key's bare value: %+v", b)
	}
	// A rule always reads a key, so criteria need one.
	validate(viewer, map[string]any{"site": "criteria", "source": `value == "down"`}, http.StatusUnprocessableEntity)

	// A diagnostic speaks in bindings, not Go types.
	shape := validate(viewer, map[string]any{"site": "criteria", "source": "component > 1", "key": "room-temperature"}, http.StatusOK)
	if len(shape.Diagnostics) != 1 || strings.Contains(shape.Diagnostics[0].Message, "rules.") ||
		shape.Diagnostics[0].Message != "invalid operation: > (mismatched types component and int)" {
		t.Fatalf("diagnostic %+v, want it to name the binding component", shape.Diagnostics)
	}

	// A correlation rule's when needs no key: its bindings are the keys it reads, and it
	// is refused as saving it would be.
	when := validate(viewer, map[string]any{"site": "correlation", "source": `event.has["room-temperature"] && event.value["room-temperature"] > 30 && relationship.protocol == "ac_power"`}, http.StatusOK)
	names := map[string]string{}
	for _, b := range when.Bindings {
		names[b.Name] = b.Type
	}
	if !when.OK || when.ResultType != "bool" || names["event.value.room-temperature"] != "float64" || names["related_event.product"] != "string" {
		t.Fatalf("a good when: %+v, want it to compile with the key it reads among the bindings", when)
	}
	noKey := validate(viewer, map[string]any{"site": "correlation", "source": `relationship.protocol == "ip" &&
  event.value["no-such-key"] > 1`}, http.StatusOK)
	if noKey.OK || len(noKey.Diagnostics) != 1 || noKey.Diagnostics[0].Line != 2 || !strings.Contains(noKey.Diagnostics[0].Message, "no-such-key") {
		t.Fatalf("a when that reads no known key: %+v, want one diagnostic on line 2 that names it", noKey)
	}
	if parts := validate(viewer, map[string]any{"site": "correlation", "source": `event.value["interface-oper-status"] == "down"`}, http.StatusOK); parts.OK {
		t.Fatalf("a when that names no part of a value that has several: %+v, want a refusal", parts)
	}

	// A value every component reports by parts is refused as creating the rule is, for who
	// may read them all. Anyone else is not told what the components report, by either.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var comp string
	if err := conn.QueryRow(ctx, `insert into component (name, product_id) select 'two-packs', id from product order by name limit 1 returning id::text`).Scan(&comp); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into property_type (name, label, data_type) values ('pack-state', 'Pack state', 'string')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		select $1::uuid, t.id, i, 'observed', i, now() from property_type t, unnest('{one,two}'::text[]) i where t.name = 'pack-state'`, comp); err != nil {
		t.Fatal(err)
	}
	const packs = `event.value["pack-state"] == "ok"`
	if whole := validate(ownerTok, map[string]any{"site": "correlation", "source": packs}, http.StatusOK); whole.OK {
		t.Error("a value that comes in parts compiles for a reader of every component, want it refused as the create is")
	}
	c.do(ownerTok, http.MethodPost, "/correlation-rules", map[string]any{"name": "packs", "event": []any{map[string]any{"sample_key": "video-signal"}}, "related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
		"relationship": map[string]any{"side": "upstream", "protocols": []string{"ac_power"}}, "time_limit": "10m", "type": "caused_by", "when": packs}, http.StatusUnprocessableEntity)
	part := userWithGrants(t, ctx, dsn, "expr-part", []grant{{role: "viewer", scopeKind: "component", scopeID: comp}})
	c.do(part, http.MethodPost, "/expressions:validate", map[string]any{"site": "correlation", "source": packs}, http.StatusOK)

	validate(viewer, map[string]any{"site": "nope", "source": "true", "key": "room-temperature"}, http.StatusUnprocessableEntity)
	validate(viewer, map[string]any{"site": "criteria", "source": "true", "key": "no-such-key"}, http.StatusUnprocessableEntity)
	validate(limited, map[string]any{"site": "criteria", "source": "true", "key": "room-temperature"}, http.StatusForbidden)
	validate(ownerTok, map[string]any{"site": "criteria", "source": "true", "key": "room-temperature"}, http.StatusOK)
}
