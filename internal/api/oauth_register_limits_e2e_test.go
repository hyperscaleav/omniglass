package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
)

// Anonymous client registration is bounded (#3235): open by necessity, since
// an MCP client registers before its person has signed in anywhere, so each
// client address registers a handful of clients at once and then one a
// minute, and every address together is held to a shared ceiling. Past
// either, a 429 with Retry-After. Skipped under -short.

// registerFrom registers a client as a caller at addr, forwarded by the
// loopback proxy the default trust believes, returning the status and the
// Retry-After a refusal carries.
func registerFrom(t *testing.T, base, addr string) (int, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"client_name": "flood", "redirect_uris": []string{oauthRedirect}})
	req, _ := http.NewRequest(http.MethodPost, base+"/oauth/register", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", addr)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		var body struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Error == "" {
			t.Errorf("a 429 from registration is not an OAuth error body (%v, %q)", err, body.Error)
		}
	}
	return resp.StatusCode, resp.Header.Get("Retry-After")
}

func TestRegistrationFromOneAddressIsRateLimited(t *testing.T) {
	t.Parallel()
	s := newMCPStack(t)
	for i := range api.OAuthRegisterSourceBurst {
		if code, _ := registerFrom(t, s.base, "203.0.113.7"); code != http.StatusCreated {
			t.Fatalf("registration %d of the burst = %d, want 201", i+1, code)
		}
	}
	code, wait := registerFrom(t, s.base, "203.0.113.7")
	if code != http.StatusTooManyRequests {
		t.Fatalf("a registration past one address's burst = %d, want 429", code)
	}
	if n, err := strconv.Atoi(wait); err != nil || n < 1 {
		t.Errorf("Retry-After = %q, want whole seconds of at least one", wait)
	}
	if code, _ := registerFrom(t, s.base, "203.0.113.8"); code != http.StatusCreated {
		t.Errorf("another address while the first is limited = %d, want 201", code)
	}
}

func TestRegistrationFromEveryAddressHasACeiling(t *testing.T) {
	t.Parallel()
	s := newMCPStack(t)
	// Each address stays inside its own burst, so only the shared ceiling
	// can refuse.
	per := api.OAuthRegisterSourceBurst / 2
	sent := 0
	for a := 0; sent < api.OAuthRegisterAllBurst; a++ {
		for i := 0; i < per && sent < api.OAuthRegisterAllBurst; i++ {
			addr := fmt.Sprintf("198.51.100.%d", a+1)
			if code, _ := registerFrom(t, s.base, addr); code != http.StatusCreated {
				t.Fatalf("registration %d (from %s) under the ceiling = %d, want 201", sent+1, addr, code)
			}
			sent++
		}
	}
	code, wait := registerFrom(t, s.base, "192.0.2.200")
	if code != http.StatusTooManyRequests {
		t.Fatalf("a fresh address past the shared ceiling = %d, want 429", code)
	}
	if wait == "" {
		t.Error("a 429 past the shared ceiling carries no Retry-After")
	}
}
