package api_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A system's alarm verbs take a system's name, so the help for the name
// argument must say system, not component (#3398). The CLI help and the API
// reference are both generated from the path parameter's doc.
func TestSystemAlarmVerbsDocumentTheNameAsASystem(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read openapi.json (run make gen): %v", err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"acknowledge", "snooze", "unsnooze"} {
		op := doc.Paths["/systems/{name}/alarms/{id}:"+verb]["post"]
		found := false
		for _, p := range op.Parameters {
			if p.Name != "name" {
				continue
			}
			found = true
			if !strings.Contains(p.Description, "system") || strings.Contains(p.Description, "component") {
				t.Errorf("%s: name doc = %q, want it to describe a system", verb, p.Description)
			}
		}
		if !found {
			t.Errorf("%s: no name parameter found", verb)
		}
	}
}
