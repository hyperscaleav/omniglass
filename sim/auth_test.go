package sim

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// newAuthComponent builds a minimal component with one route for auth tests.
// The route renders a fixed body so a successful response is easy to
// distinguish from a 401.
func newAuthComponent(t *testing.T, auth HTTPAuth) *Component {
	t.Helper()
	dev := NewComponent("d", "auth-host", net.ParseIP("127.0.0.1"), "p", 1,
		map[string]any{"ok": true})
	dev.HTTPAuth = auth
	serveText(t, dev, "GET /api/status", "application/json", `{"status":"ok"}`)
	serveRoute(t, dev, "POST /api/power", func(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
		if v, ok := r.Body["power"]; ok {
			if err := d.Write("power", v); err != nil {
				return spec.HTTPResponse{Status: http.StatusInternalServerError, Body: err.Error()}
			}
		}
		return spec.HTTPResponse{ContentType: "application/json", Body: `{"ok":true}`}
	})
	return dev
}

func TestHTTPAuth_NoneAcceptsEverything(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{})

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200 (no auth = open)", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Errorf("body = %s", w.Body.String())
	}
}

func TestHTTPAuth_BasicMissingChallengesWithRealm(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:     HTTPAuthBasic,
		User:     "admin",
		Password: "letmein",
		Realm:    "Boreal Edge",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	got := w.Header().Get("WWW-Authenticate")
	if !strings.HasPrefix(got, "Basic ") {
		t.Errorf("WWW-Authenticate = %q, want Basic challenge", got)
	}
	if !strings.Contains(got, `realm="Boreal Edge"`) {
		t.Errorf("WWW-Authenticate = %q, want realm=Boreal Edge", got)
	}
}

func TestHTTPAuth_BasicWrongPasswordRejected(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:     HTTPAuthBasic,
		User:     "admin",
		Password: "letmein",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	req.SetBasicAuth("admin", "nope")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestHTTPAuth_BasicCorrectCredentialsAccepted(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:     HTTPAuthBasic,
		User:     "admin",
		Password: "letmein",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	req.SetBasicAuth("admin", "letmein")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

func TestHTTPAuth_BasicRealmDefaultsToHostname(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:     HTTPAuthBasic,
		User:     "admin",
		Password: "letmein",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	got := w.Header().Get("WWW-Authenticate")
	if !strings.Contains(got, `realm="auth-host"`) {
		t.Errorf("WWW-Authenticate = %q, want realm=auth-host (hostname fallback)", got)
	}
}

func TestHTTPAuth_BasicGateBlocksMutation(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:     HTTPAuthBasic,
		User:     "admin",
		Password: "letmein",
	})

	// POST without auth should be rejected, and the mutation must not
	// run. Otherwise the gate is decorative.
	req := httptest.NewRequest("POST", "/api/power",
		strings.NewReader(`{"power":"off"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("POST status = %d, want 401", w.Code)
	}
	if got, ok := dev.State()["power"]; ok {
		t.Errorf("power was mutated to %v despite 401; auth gate did not block mutate", got)
	}
}

func TestHTTPAuth_HeaderMissingRejected(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:       HTTPAuthHeader,
		APIKey:     "secret-key-123",
		HeaderName: "X-API-Key",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"X-API-Key"`) {
		t.Errorf("body = %s, want it to name the expected header", w.Body.String())
	}
}

func TestHTTPAuth_HeaderWrongKeyRejected(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:       HTTPAuthHeader,
		APIKey:     "secret-key-123",
		HeaderName: "X-API-Key",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	req.Header.Set("X-API-Key", "wrong")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestHTTPAuth_HeaderCorrectKeyAccepted(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:       HTTPAuthHeader,
		APIKey:     "secret-key-123",
		HeaderName: "X-API-Key",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	req.Header.Set("X-API-Key", "secret-key-123")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

func TestHTTPAuth_HeaderDefaultsToXAPIKey(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:   HTTPAuthHeader,
		APIKey: "k",
		// HeaderName intentionally empty.
	})

	// Wrong header name still 401s.
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.Header.Set("Authorization", "k")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("status = %d, want 401 with non-default header", w.Code)
	}

	// Default X-API-Key passes.
	req2 := httptest.NewRequest("GET", "/api/status", nil)
	req2.Header.Set("X-API-Key", "k")
	w2 := httptest.NewRecorder()
	dev.ServeHTTP(w2, req2)
	if w2.Code != 200 {
		t.Fatalf("status = %d, want 200 with default header", w2.Code)
	}
}

func TestHTTPAuth_HeaderCustomNameHonored(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{
		Mode:       HTTPAuthHeader,
		APIKey:     "k",
		HeaderName: "X-Polaris-Token",
	})

	req := httptest.NewRequest("GET", "/api/status", nil)
	req.Header.Set("X-Polaris-Token", "k")
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

func TestHTTPAuth_PublicPathBypassesGate(t *testing.T) {
	// A header-auth component exposing a landing page that has to be
	// reachable without the API key, so the user can paste it into a
	// form. Requests to "/" go through; everything else still 401s.
	dev := newAuthComponent(t, HTTPAuth{
		Mode:        HTTPAuthHeader,
		APIKey:      "k",
		HeaderName:  "X-API-Key",
		PublicPaths: []string{"/"},
	})
	serveText(t, dev, "GET /", "text/html", `<html>landing</html>`)

	// Public path passes without a key.
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Errorf("public path status = %d, want 200", w.Code)
	}

	// Non-public path still gated.
	req2 := httptest.NewRequest("GET", "/api/status", nil)
	w2 := httptest.NewRecorder()
	dev.ServeHTTP(w2, req2)
	if w2.Code != 401 {
		t.Errorf("gated path status = %d, want 401", w2.Code)
	}
}

func TestHTTPAuth_UnknownModeFailsClosed(t *testing.T) {
	// A typo in a profile must not silently leave the component wide open.
	dev := newAuthComponent(t, HTTPAuth{Mode: HTTPAuthMode("bogus")})

	req := httptest.NewRequest("GET", "/api/status", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("unknown auth mode status = %d, want 401 (fail closed)", w.Code)
	}
}

func TestHTTPAuthFromProfile_OpenWhenEnforceFalse(t *testing.T) {
	// A profile that declares basic credentials but does not opt into
	// enforcement must produce an open gate. This is the backward-compat
	// guarantee for every existing profile.
	got := httpAuthFromProfile(wire.Auth{
		Type:            "basic",
		DefaultUser:     "admin",
		DefaultPassword: "secret",
		// Enforce: false (zero value).
	})
	if got.Mode != HTTPAuthNone {
		t.Errorf("Mode = %q, want HTTPAuthNone for non-enforced profile", got.Mode)
	}
}

func TestHTTPAuthFromProfile_BasicEnforced(t *testing.T) {
	got := httpAuthFromProfile(wire.Auth{
		Type:            "basic",
		DefaultUser:     "admin",
		DefaultPassword: "letmein",
		Realm:           "Edge",
		Enforce:         true,
	})
	if got.Mode != HTTPAuthBasic {
		t.Errorf("Mode = %q, want HTTPAuthBasic", got.Mode)
	}
	if got.User != "admin" || got.Password != "letmein" {
		t.Errorf("creds = %q/%q, want admin/letmein", got.User, got.Password)
	}
	if got.Realm != "Edge" {
		t.Errorf("Realm = %q, want Edge", got.Realm)
	}
}

func TestHTTPAuthFromProfile_HeaderEnforced(t *testing.T) {
	got := httpAuthFromProfile(wire.Auth{
		Type:    "header",
		APIKey:  "k",
		Header:  "X-Polaris-Token",
		Enforce: true,
	})
	if got.Mode != HTTPAuthHeader {
		t.Errorf("Mode = %q, want HTTPAuthHeader", got.Mode)
	}
	if got.APIKey != "k" {
		t.Errorf("APIKey = %q, want k", got.APIKey)
	}
	if got.HeaderName != "X-Polaris-Token" {
		t.Errorf("HeaderName = %q, want X-Polaris-Token", got.HeaderName)
	}
}

// TestHTTPAuthFromProfile_CatalogProfiles loads the shipped catalog (profiles
// and families) and asserts each HTTP interface produces the auth mode it
// claims. This
// is the regression catch for "I changed the YAML and forgot to flip
// enforce" or "I renamed a field".
func TestHTTPAuthFromProfile_CatalogProfiles(t *testing.T) {
	cat := shippedEngine(t).cat

	expected := map[string]HTTPAuthMode{
		"boreal-edge":   HTTPAuthDigest,
		"boreal-beam":   HTTPAuthDigest,
		"boreal-cast":   HTTPAuthHeader,
		"kestrel-bar":   HTTPAuthBasic,
		"kestrel-relay": HTTPAuthBasic,
		"kestrel-gaze":  HTTPAuthBasic,
		"polaris-dsp":   HTTPAuthHeader,
		"newtron-panel": HTTPAuthForm,
	}

	for name, want := range expected {
		def, ok := cat.Lookup(name)
		if !ok {
			t.Errorf("definition %q not loaded", name)
			continue
		}
		surfaces := def.Surfaces()
		var httpIface *wire.Interface
		for i := range surfaces {
			if surfaces[i].Protocol == "http" {
				httpIface = &surfaces[i]
				break
			}
		}
		if httpIface == nil {
			t.Errorf("profile %q has no http interface", name)
			continue
		}
		got := httpAuthFromProfile(httpIface.Auth).Mode
		if got != want {
			t.Errorf("profile %q HTTPAuth.Mode = %q, want %q", name, got, want)
		}
	}
}

func TestHTTPAuthFromProfile_UnknownTypeIsOpen(t *testing.T) {
	// A typo'd auth type with enforce: true should be treated as open
	// rather than fail-closed at the profile-decoding layer; the gate
	// itself fail-closes on unknown modes, which catches the case where
	// the runtime mode is set directly. Profiles get a startup warning
	// elsewhere instead.
	got := httpAuthFromProfile(wire.Auth{
		Type:    "oauth-bearer",
		Enforce: true,
	})
	if got.Mode != HTTPAuthNone {
		t.Errorf("Mode = %q, want HTTPAuthNone for unknown type", got.Mode)
	}
}

// The bearer and query auth faces (#902): a token in the Authorization
// header, or an api key in a named query parameter, each refusing a wrong or
// missing credential with 401.
func TestHTTPAuth_BearerAndQuery(t *testing.T) {
	bearer := newAuthComponent(t, HTTPAuth{Mode: HTTPAuthBearer, APIKey: "tok-1"})
	query := newAuthComponent(t, HTTPAuth{Mode: HTTPAuthQuery, APIKey: "k-1", QueryName: "key"})
	cases := []struct {
		dev   *Component
		path  string
		auth  string
		want  int
		label string
	}{
		{bearer, "/api/status", "Bearer tok-1", 200, "the right token"},
		{bearer, "/api/status", "Bearer tok-2", 401, "a wrong token"},
		{bearer, "/api/status", "", 401, "no token"},
		{bearer, "/api/status", "tok-1", 401, "a token without its scheme"},
		{query, "/api/status?key=k-1", "", 200, "the right key"},
		{query, "/api/status?key=k-2", "", 401, "a wrong key"},
		{query, "/api/status?apikey=k-1", "", 401, "the key under another name"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", tc.path, nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		w := httptest.NewRecorder()
		tc.dev.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.label, w.Code, tc.want)
		}
	}
	if got := httpAuthFromProfile(wire.Auth{Type: "query", APIKey: "k", Query: "token", Enforce: true}); got.Mode != HTTPAuthQuery || got.QueryName != "token" {
		t.Fatalf("a query profile = %+v", got)
	}
	if got := httpAuthFromProfile(wire.Auth{Type: "bearer", APIKey: "t", Enforce: true}); got.Mode != HTTPAuthBearer || got.APIKey != "t" {
		t.Fatalf("a bearer profile = %+v", got)
	}
}
