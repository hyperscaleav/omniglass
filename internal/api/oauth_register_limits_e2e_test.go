package api_test

import (
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/egress"
)

// Anonymous client registration is bounded (#3235): open by necessity, since
// an MCP client registers before its person has signed in anywhere, so each
// client address registers a handful of clients at once and then one a
// minute, and every address together is held to a shared ceiling (that one
// is pinned with a frozen clock in internal/ingress). Past either, a 429 with
// Retry-After. A metadata-document client is stored by authorize, so a read
// that would store a new one is charged to the same bounds. Skipped under -short.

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

// Every https path on the document server serves a document naming its own
// URL, so each path is a distinct metadata-document client.
func TestMetadataDocumentReadsShareTheRegistrationLimit(t *testing.T) {
	t.Parallel()
	var fetches atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(clientDoc(srv.URL + r.URL.Path))
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	p, err := egress.ParsePolicy([]string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	s := newMCPStack(t, api.WithEgressOptions(egress.Options{RootCAs: roots}), api.WithMetadataFetchPolicy(p))

	authorize := func(path string) (int, string) {
		q := url.Values{
			"response_type": {"code"}, "client_id": {srv.URL + path}, "redirect_uri": {oauthRedirect},
			"code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, "code_challenge_method": {"S256"},
		}
		req, _ := http.NewRequest(http.MethodGet, s.base+"/oauth/authorize?"+q.Encode(), nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Retry-After")
	}
	for i := range api.OAuthRegisterSourceBurst {
		if code, _ := authorize("/c/" + strconv.Itoa(i)); code != http.StatusFound {
			t.Fatalf("document client %d of the burst = %d, want 302 to consent", i+1, code)
		}
	}
	code, wait := authorize("/c/past")
	if code != http.StatusTooManyRequests || wait == "" {
		t.Fatalf("a new document client past the address's burst = %d (Retry-After %q), want 429 with Retry-After", code, wait)
	}
	if got := fetches.Load(); got != int32(api.OAuthRegisterSourceBurst) {
		t.Errorf("document fetches = %d, want %d: a refused authorize still fetched", got, api.OAuthRegisterSourceBurst)
	}
	// A stored, fresh document client costs nothing: its next authorize
	// neither fetches nor is refused.
	if code, _ := authorize("/c/0"); code != http.StatusFound {
		t.Errorf("a fresh stored document client past the burst = %d, want 302", code)
	}
	// A stored document client whose read has gone stale is read again
	// without a charge: the read updates its row and adds no client, so an
	// address (or a flood elsewhere) that spent the limit never stops a
	// known client signing in.
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(s.ctx)
	if _, err := conn.Exec(s.ctx, `update oauth_client set fetched_at = now() - interval '11 minutes' where metadata_url = $1`, srv.URL+"/c/1"); err != nil {
		t.Fatal(err)
	}
	before := fetches.Load()
	if code, _ := authorize("/c/1"); code != http.StatusFound {
		t.Errorf("a stale stored document client past the burst = %d, want 302", code)
	}
	if fetches.Load() != before+1 {
		t.Error("a stale stored document client was not read again")
	}
	if code, _ := registerFrom(t, s.base, "203.0.113.9"); code != http.StatusTooManyRequests {
		t.Errorf("a registration from the address that spent its burst on documents = %d, want 429", code)
	}
}
