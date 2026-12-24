package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A slot asks for a service the way it asks for a display: by the component
// type it accepts (#3756). A slot that accepts UCC Service takes a UCC platform
// and refuses a recording service, naming what the service is and what the
// slot wants. A slot that accepts the whole Service group takes either, and
// neither the generic service nor a display.
func TestASlotAcceptsAKindOfServiceAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	for name, componentType := range map[string]string{
		"ucc": "ucc-service", "recording": "recording-service", "booking": "booking-service",
		"desk": "generic-service", "wall": "display",
	} {
		product := storagetest.MintProduct(t, ctx, gw, componentType).Name
		c.do(tok, http.MethodPost, "/components", map[string]any{"name": name, "product": product}, http.StatusCreated)
	}

	// Each slot, and what may fill it. A system of its own for each pair, since
	// a component fills one slot per system.
	kinds := []struct {
		accepts string
		takes   []string
		refuses map[string]string // component, and the type its refusal names
	}{
		{"ucc-service", []string{"ucc"}, map[string]string{"recording": "recording-service", "booking": "booking-service", "desk": "generic-service"}},
		{"booking-service", []string{"booking"}, map[string]string{"ucc": "ucc-service"}},
		{"recording-service", []string{"recording"}, map[string]string{"ucc": "ucc-service"}},
		{"service", []string{"ucc", "booking", "recording"}, map[string]string{"desk": "generic-service", "wall": "display"}},
	}
	for _, k := range kinds {
		system := "needs-" + k.accepts
		c.do(tok, http.MethodPost, "/systems", map[string]any{"name": system}, http.StatusCreated)
		c.do(tok, http.MethodPatch, "/systems/"+system+"/slots/platform", map[string]any{
			"label": "Platform", "accepted_types": []string{k.accepts},
		}, http.StatusOK)
		for component, is := range k.refuses {
			body := string(c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusUnprocessableEntity))
			if want := `component \"` + component + `\" is a ` + is + `; slot \"Platform\" wants a ` + k.accepts; !strings.Contains(body, want) {
				t.Errorf("a %s slot refused %s with %s, want it to say %s", k.accepts, component, body, want)
			}
		}
		for _, component := range k.takes {
			c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusNoContent)
		}
	}
}
