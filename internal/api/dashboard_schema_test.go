package api

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// The committed JSON Schema is the one the Go types make. A change to the
// document that is not followed by make gen fails here.
func TestDashboardSchemaIsCurrent(t *testing.T) {
	t.Parallel()
	want, err := DashboardSchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../api/dashboard.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("api/dashboard.schema.json is stale: run make gen and commit the result")
	}
	var doc struct {
		Schema     string                     `json:"$schema"`
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Properties["$schema"] == nil {
		t.Error("the schema refuses a document that names its schema, which the server takes")
	}
	if doc.Schema == "" || len(doc.Required) != 2 || doc.Properties["widgets"] == nil || doc.Defs["ViewBindingBody"] == nil {
		t.Fatalf("the schema does not stand on its own: %s %v %v", doc.Schema, doc.Required, doc.Defs)
	}
}
