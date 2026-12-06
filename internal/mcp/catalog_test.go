package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/mcp/mcpgen"
	"github.com/hyperscaleav/omniglass/internal/mcp/tooldef"
)

// The served catalog is exactly what the generator builds from the committed
// spec (#1162): a stamp added or removed in Go without `make gen`, or a route
// changed under a tool, fails here in `make test`, before the gen-drift gate.
func TestCatalogMatchesTheSpec(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	want, err := mcpgen.Build(raw)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(want) != len(catalog) {
		t.Fatalf("catalog has %d tools, the spec stamps %d: run make gen", len(catalog), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(want[i], catalog[i]) {
			t.Fatalf("tool %s differs from the spec: run make gen\n got %+v\nwant %+v", want[i].Name, catalog[i], want[i])
		}
	}
}

// Every tool path is relative to the spec's one server URL, which the
// dispatcher prefixes.
func TestAPIBaseIsTheSpecsServer(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	var doc struct {
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Servers) != 1 {
		t.Fatalf("spec servers = %+v (%v), want exactly one", doc.Servers, err)
	}
	if doc.Servers[0].URL != apiBase {
		t.Errorf("spec server %q, dispatcher prefix %q", doc.Servers[0].URL, apiBase)
	}
}

// The batch creates write in bulk: each is gated by its collection's create,
// so the rule classes it a write (the systems batch a credential destination), and a client confirms it as one rather than
// running it as a read-only, idempotent preview (#2368, #2369).
func TestBatchCreatesAreWriteTools(t *testing.T) {
	for _, name := range []string{"batch-create-locations", "batch-create-systems", "batch-create-components"} {
		found := false
		for _, d := range catalog {
			if d.Name != name {
				continue
			}
			found = true
			// A batch of systems may attach with a secret (slots, #3289), so
			// it is a credential destination, the write class above a write.
			want := tooldef.ClassWrite
			if name == "batch-create-systems" {
				want = tooldef.ClassCredentialDestination
			}
			if d.Annotations.ReadOnly || d.Annotations.Idempotent || d.Class != want {
				t.Errorf("%s is classed %s (read-only %t, idempotent %t), want %s", name, d.Class, d.Annotations.ReadOnly, d.Annotations.Idempotent, want)
			}
		}
		if !found {
			t.Errorf("%s is not an MCP tool", name)
		}
	}
}

// A system create given slots may attach a component with a secret input, so
// both system creates are credential destinations (#3289): an agent policy
// that asks before binding a secret asks before these too.
func TestTheSystemCreatesAreCredentialDestinations(t *testing.T) {
	for _, name := range []string{"create-system", "batch-create-systems"} {
		found := false
		for _, d := range catalog {
			if d.Name != name {
				continue
			}
			found = true
			if d.Class != tooldef.ClassCredentialDestination {
				t.Errorf("%s is class %s, want %s", name, d.Class, tooldef.ClassCredentialDestination)
			}
		}
		if !found {
			t.Errorf("%s is not in the MCP catalog", name)
		}
	}
}
