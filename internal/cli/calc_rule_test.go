package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCalcRuleCommands drives the generated `calc-rule create` and
// `calc-rule rename` (#995) against a canned server: create posts the inputs
// and reduce given as JSON flags, and rename posts the :rename custom method
// on the rule's current name.
func TestCalcRuleCommands(t *testing.T) {
	var method, path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = nil
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(`{"id":"0b6f8d2e-6f4e-4f7a-9d55-3c1f2d7a9e10","name":"temp-mean"}`))
	}))
	defer srv.Close()

	out, err := runCLI(t, "calc-rule", "create", "--name", "temp-mean",
		"--inputs", `[{"alias":"t","key":"room-temperature"}]`, "--reduce", `{"expr":"avg(t)"}`, "--output-key", "avg-temp",
		"--server", srv.URL)
	if err != nil {
		t.Fatalf("create failed: %v (%s)", err, out)
	}
	inputs, _ := body["inputs"].([]any)
	reduce, _ := body["reduce"].(map[string]any)
	if method != http.MethodPost || path != "/api/v1/calc-rules" || len(inputs) != 1 || reduce["expr"] != "avg(t)" || body["output_key"] != "avg-temp" {
		t.Fatalf("the CLI sent %s %s %v, want POST /api/v1/calc-rules with the inputs, reduce and output key", method, path, body)
	}

	// A system rule is its own catalog (#3256), and a rule computes where a
	// binding says.
	out, err = runCLI(t, "system-calc-rule", "create", "--name", "room-mean",
		"--inputs", `[{"alias":"t","key":"room-temperature"}]`, "--reduce", `{"expr":"avg(t)"}`, "--output-key", "avg-temp",
		"--server", srv.URL)
	if err != nil {
		t.Fatalf("system create failed: %v (%s)", err, out)
	}
	if method != http.MethodPost || path != "/api/v1/system-calc-rules" || body["output_key"] != "avg-temp" || body["owner_kind"] != nil {
		t.Fatalf("the CLI sent %s %s %v, want POST /api/v1/system-calc-rules with no owner kind", method, path, body)
	}
	out, err = runCLI(t, "calc-rule", "binding", "create", "temp-mean", "--product", "generic-device", "--server", srv.URL)
	if err != nil {
		t.Fatalf("binding create failed: %v (%s)", err, out)
	}
	if method != http.MethodPost || path != "/api/v1/calc-rules/local/temp-mean/bindings" || body["product"] != "generic-device" {
		t.Fatalf("the CLI sent %s %s %v, want POST /api/v1/calc-rules/local/temp-mean/bindings {product: generic-device}", method, path, body)
	}

	out, err = runCLI(t, "calc-rule", "rename", "temp-mean", "--name", "temp-peak", "--server", srv.URL)
	if err != nil {
		t.Fatalf("rename failed: %v (%s)", err, out)
	}
	if method != http.MethodPost || path != "/api/v1/calc-rules/local/temp-mean:rename" || body["name"] != "temp-peak" {
		t.Fatalf("the CLI sent %s %s %v, want POST /api/v1/calc-rules/local/temp-mean:rename {name: temp-peak}", method, path, body)
	}
}
