package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestLargeWholeNumberRefused pins #4420: a value field of any type is read as
// a decimal, which holds whole numbers exactly only up to 9007199254740991, so
// a larger one answers 422 naming the field and the limit, never stores another
// number. Skipped under -short.
func TestLargeWholeNumberRefused(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	refused := func(method, path, body string, fields ...string) {
		t.Helper()
		var got struct {
			Detail string `json:"detail"`
			Errors []struct {
				Location string `json:"location"`
			} `json:"errors"`
		}
		raw := c.do(tok, method, path, json.RawMessage(body), http.StatusUnprocessableEntity)
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("decode %s %s: %v", method, path, err)
		}
		var at []string
		for _, e := range got.Errors {
			at = append(at, e.Location)
		}
		if !slices.Equal(at, fields) {
			t.Errorf("%s %s names %q, want %q: %s", method, path, at, fields, raw)
		}
		if !strings.Contains(got.Detail, "9007199254740991") {
			t.Errorf("%s %s does not name the limit: %q", method, path, got.Detail)
		}
	}
	variable := func(name, valueType, value string) string {
		return `{"name":"` + name + `","owner_kind":"platform","value_type":"` + valueType + `","value":` + value + `}`
	}

	refused(http.MethodPost, "/variables", variable("big", "int", "9007199254740993"), "body.value")
	refused(http.MethodPost, "/variables", variable("big", "int", "9007199254740992"), "body.value")
	refused(http.MethodPost, "/variables", variable("big", "int", "-9007199254740993"), "body.value")
	refused(http.MethodPost, "/variables", variable("big", "float", "9007199254740993"), "body.value")
	refused(http.MethodPost, "/variables", variable("big", "json", "123456789012345678901234567890"), "body.value")
	refused(http.MethodPost, "/variables", variable("big", "json", `{"a":{"b":9007199254740993}}`), "body.value.a.b")
	refused(http.MethodPost, "/variables", variable("big", "json", `[1,[9007199254740993]]`), "body.value[1][0]")

	// Up to the limit, and every decimal, is kept as before. Digits in text are text.
	for name, value := range map[string]string{
		"top": "9007199254740991", "bottom": "-9007199254740991", "thousand": "1e3",
		"decimal": "1.5", "text": `"9007199254740993"`, "huge-decimal": "1e20",
	} {
		c.do(tok, http.MethodPost, "/variables", json.RawMessage(variable(name, "json", value)), http.StatusCreated)
	}
	var list struct {
		Variables []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/variables", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	var topID string
	for _, v := range list.Variables {
		got[v.Name] = string(v.Value)
	}
	for name, want := range map[string]string{
		"top": "9007199254740991", "bottom": "-9007199254740991", "thousand": "1000",
		"decimal": "1.5", "text": `"9007199254740993"`, "huge-decimal": "100000000000000000000",
	} {
		if got[name] != want {
			t.Errorf("variable %s reads %s, want %s", name, got[name], want)
		}
	}

	var one struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/variables", json.RawMessage(variable("edit", "int", "1")), http.StatusCreated), &one); err != nil {
		t.Fatal(err)
	}
	topID = one.ID
	refused(http.MethodPatch, "/variables/"+topID, `{"value":9007199254740993}`, "body.value")

	// Every other shape a value rides in.
	c.do(tok, http.MethodPost, "/components", map[string]any{"name": "big-cmp", "product": "generic-device"}, http.StatusCreated)
	refused(http.MethodPut, "/components/big-cmp/properties/serial-number", `{"value":9007199254740993}`, "body.value")
	refused(http.MethodPost, "/property-types",
		`{"name":"big-prop","data_type":"int","validation":{"maximum":9007199254740993}}`, "body.validation.maximum")
	refused(http.MethodPost, "/event-types",
		`{"name":"big-event","payload_schema":{"enum":[1,9007199254740993]}}`, "body.payload_schema.enum[1]")
	refused(http.MethodPost, "/command-types",
		`{"name":"big-command","params_schema":{"maximum":9007199254740993}}`, "body.params_schema.maximum")
	refused(http.MethodPatch, "/settings/notification", `{"retention_days":9007199254740993}`, "body.retention_days")
	// A push refuses the whole batch over a value, as it does over a schema one.
	refused(http.MethodPost, "/telemetry:push",
		`{"owner":{"kind":"component","ref":"big-cmp"},"records":[{"record_key":{"key":"serial-number","value":"1"},"events":[{"name":"x","payload":{"id":9007199254740993}}]}]}`,
		"body.records[0].events[0].payload.id")

	// A caller with no credential learns nothing about the body.
	c.do("", http.MethodPost, "/variables", json.RawMessage(variable("big", "int", "9007199254740993")), http.StatusUnauthorized)
}
