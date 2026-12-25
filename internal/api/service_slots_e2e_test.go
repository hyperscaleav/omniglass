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
// slot takes, by the names a person sees. A slot that accepts the whole Service group takes either, and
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
		wants   string            // the accepted type, as the refusal says it
		refuses map[string]string // component, and the type its refusal names
	}{
		{"ucc-service", []string{"ucc"}, "a UCC Service", map[string]string{"recording": "Recording Service", "booking": "Booking Service", "desk": "Generic Service"}},
		{"booking-service", []string{"booking"}, "a Booking Service", map[string]string{"ucc": "UCC Service"}},
		{"recording-service", []string{"recording"}, "a Recording Service", map[string]string{"ucc": "UCC Service"}},
		{"service", []string{"ucc", "booking", "recording"}, "a Service", map[string]string{"desk": "Generic Service", "wall": "Display"}},
	}
	for _, k := range kinds {
		system := "needs-" + k.accepts
		c.do(tok, http.MethodPost, "/systems", map[string]any{"name": system}, http.StatusCreated)
		c.do(tok, http.MethodPatch, "/systems/"+system+"/slots/platform", map[string]any{
			"label": "Platform", "accepted_types": []string{k.accepts},
		}, http.StatusOK)
		for component, is := range k.refuses {
			body := string(c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusUnprocessableEntity))
			if want := is + " can't fill Platform, which takes " + k.wants; !strings.Contains(body, want) {
				t.Errorf("a %s slot refused %s with %s, want it to say %s", k.accepts, component, body, want)
			}
		}
		for _, component := range k.takes {
			c.do(tok, http.MethodPut, "/systems/"+system+"/slots/platform/assignments/"+component, nil, http.StatusNoContent)
		}
	}

	// A component labelled for what it is called says what it is as well, and
	// so does one of the right type that is not a product the slot pins.
	c.do(tok, http.MethodPatch, "/components/recording", map[string]any{"label": "Lecture Capture"}, http.StatusOK)
	if body := string(c.do(tok, http.MethodPut, "/systems/needs-ucc-service/slots/platform/assignments/recording", nil, http.StatusUnprocessableEntity)); !strings.Contains(body, "Lecture Capture (Recording Service) can't fill Platform, which takes a UCC Service") {
		t.Errorf("the refusal reads %s", body)
	}
	pinned := storagetest.MintProduct(t, ctx, gw, "ucc-service")
	c.do(tok, http.MethodPatch, "/systems/needs-ucc-service/slots/pinned", map[string]any{
		"label": "Pinned", "accepted_types": []string{"ucc-service"}, "pinned_products": []string{pinned.Name},
	}, http.StatusOK)
	other := storagetest.MintProduct(t, ctx, gw, "ucc-service")
	c.do(tok, http.MethodPost, "/components", map[string]any{"name": "other", "label": "Spare", "product": other.Name}, http.StatusCreated)
	if body := string(c.do(tok, http.MethodPut, "/systems/needs-ucc-service/slots/pinned/assignments/other", nil, http.StatusUnprocessableEntity)); !strings.Contains(body, "Spare ("+other.Label+") can't fill Pinned, which takes only "+pinned.Label) {
		t.Errorf("the pinned refusal reads %s", body)
	}
}
