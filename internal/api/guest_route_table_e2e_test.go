package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// publicOps are the routes that run no authentication at all, so no
// user, the guest included, is refused or admitted by its grants there.
// Each is in the ungated allow-list (asserted below), where its reason lives.
// The list is pinned: a new public route fails the test until it is added.
var publicOps = map[string]bool{
	"POST /auth/login":       true,
	"POST /auth/logout":      true,
	"GET /healthz":           true,
	"GET /auth/status":       true,
	"POST /outposts:claim":   true,
	"GET /webhooks/{token}":  true,
	"HEAD /webhooks/{token}": true,
	"POST /webhooks/{token}": true,
	// Guest sign-in (#3226): the one public POST beside login that starts a
	// session, and only for the read-only platform guest, while it is on.
	"POST /auth/guest": true,
}

// readPosts are the POSTs a guest may make: each one a read whose query
// rides in a body, and each one reviewed as writing nothing. The route table
// must hold exactly these, so a new POST gated by a read permission fails the
// test until someone checks it writes nothing and adds it here.
var readPosts = map[string]bool{
	"POST /views:run":          true,
	"POST /calc-rules:preview": true,
	// A system calc rule's preview: the same read-only transaction as a
	// component rule's (PreviewCalcRule, #3256).
	"POST /system-calc-rules:preview":                     true,
	"POST /event-rules:preview":                           true,
	"POST /expressions:validate":                          true,
	"POST /drivers:validate":                              true,
	"POST /notification-types/{namespace}/{name}:preview": true,
	// A system event rule evaluated against a system as it reads now
	// (PreviewSystemEventRule reads through the pool and writes nothing).
	"POST /system-event-rules:preview": true,
	// A correlation rule's preview: one transaction Postgres holds to reading
	// (PreviewCorrelationRule, #4197).
	"POST /correlation-rules:preview": true,
	// The capacity sizing: the model run on the body's volumes, no database
	// read and no write (TestCapacitySizeIsPure).
	"POST /platform/capacity:size": true,
}

// guestReads is the test's own statement of which requests read: a GET or a
// HEAD, or a POST gated by a <resource>:read permission whose query rides in
// the body, outside the caller's own /auth/me state. Everything else writes.
func guestReads(op apiOp) bool {
	switch op.method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		tokens := strings.Split(op.perm, ":")
		return len(tokens) == 2 && tokens[1] == "read" && !strings.HasPrefix(op.path, "/auth/me")
	}
	return false
}

// statusOf sends one request and returns its status as soon as the headers
// arrive, without reading the body, so a streaming route (an SSE follow)
// answers like any other.
func statusOf(t *testing.T, base, tok, method, path string, body any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1"+path, rdr)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// TestGuestReadsWhatAViewerReadsAndWritesNothing drives the whole route table,
// read from the generated spec so a new route is covered the day it lands
// (#3226). Two people sign in with a password, as a visitor does: a viewer and
// a guest, both granted over the whole fleet. Every request that reads answers
// the guest exactly as it answers the viewer (the same status: a read the
// viewer may make, the guest may make; one the viewer is refused, so is the
// guest), and every request that writes, the self-service lanes no permission
// gates included, refuses the guest with a 403. The public routes are the
// only ones left out, since they authenticate no one.
func TestGuestReadsWhatAViewerReadsAndWritesNothing(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	owner := bootstrapOwnerTok(t, ctx, gw)
	// Something to read: a location, so the lists are not all empty.
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	person := func(username, role string) string {
		t.Helper()
		var u struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, "/users", map[string]string{"username": username, "password": "orange-boat-42x"}, http.StatusCreated), &u); err != nil {
			t.Fatal(err)
		}
		c.do(owner, http.MethodPost, "/users/"+u.ID+"/grants", map[string]any{"role": role, "scope_kind": "all"}, http.StatusCreated)
		b, _ := json.Marshal(map[string]string{"username": username, "password": "orange-boat-42x"})
		resp, err := http.Post(srv.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("sign in as %s: %v %v", username, err, resp)
		}
		defer resp.Body.Close()
		for _, ck := range resp.Cookies() {
			if ck.Name == "og-session" {
				return ck.Value
			}
		}
		t.Fatalf("sign in as %s: no session cookie", username)
		return ""
	}
	viewer := person("vera", "viewer")
	// The guest signs in as a visitor does: guest sign-in, turned on.
	c.do(owner, http.MethodPatch, "/settings/auth", map[string]any{"guest_enabled": true}, http.StatusOK)
	_, guest := guestSignIn(t, srv.URL)

	ops := operations(t, gw)
	sort.Slice(ops, func(i, j int) bool { return ops[i].path+ops[i].method < ops[j].path+ops[j].method })
	var reads, refusedReads, selfReads, writes int
	// Every route that runs no authentication is one listed here, and every
	// listed one is in the spec: a new public route is a security decision.
	inSpec := map[string]bool{}
	for _, op := range ops {
		inSpec[op.method+" "+op.path] = true
		if code := statusOf(t, srv.URL, "", op.method, strings.NewReplacer("{", "", "}", "").Replace(op.path), map[string]any{}); code != http.StatusUnauthorized && !publicOps[op.method+" "+op.path] && !ungated[op.method+" "+op.path] {
			t.Errorf("%s answers %d with no credential: a public route not listed in publicOps", op.method+" "+op.path, code)
		}
	}
	for k := range publicOps {
		if !inSpec[k] {
			t.Errorf("%s is listed public but is not in the spec", k)
		}
	}
	for _, op := range ops {
		key := op.method + " " + op.path
		if publicOps[key] {
			if !ungated[key] {
				t.Errorf("%s is listed public here but not in the ungated allow-list", key)
			}
			continue
		}
		path := op.path
		for _, p := range op.pathParams {
			path = strings.ReplaceAll(path, "{"+p+"}", "x")
		}
		var body any
		if op.method == http.MethodPost || op.method == http.MethodPatch || op.method == http.MethodPut {
			body = map[string]any{}
		}
		if !guestReads(op) {
			writes++
			if code := statusOf(t, srv.URL, guest, op.method, path, body); code != http.StatusForbidden {
				t.Errorf("%s as guest = %d, want 403: a guest writes nothing", key, code)
			}
			continue
		}
		// A GET gated by a permission that is not a read (a viewer's own
		// omnibot conversations, its alarm subscriptions) is refused the
		// guest, whatever the viewer gets: guest holds no such permission.
		if tokens := strings.Split(op.perm, ":"); len(tokens) > 1 && tokens[1] != "read" {
			selfReads++
			if code := statusOf(t, srv.URL, guest, op.method, path, body); code != http.StatusForbidden {
				t.Errorf("%s as guest = %d, want 403: its gate %s is not a read", key, code, op.perm)
			}
			continue
		}
		reads++
		want := statusOf(t, srv.URL, viewer, op.method, path, body)
		got := statusOf(t, srv.URL, guest, op.method, path, body)
		if want == http.StatusForbidden {
			refusedReads++
		}
		if got != want {
			t.Errorf("%s as guest = %d, as viewer = %d: a guest reads exactly what a viewer reads", key, got, want)
		}
	}
	seen := map[string]bool{}
	for _, op := range ops {
		if op.method == http.MethodPost && guestReads(op) {
			seen[op.method+" "+op.path] = true
			if !readPosts[op.method+" "+op.path] {
				t.Errorf("%s is a POST a guest may make (gated by %s): check it writes nothing, then add it to readPosts", op.method+" "+op.path, op.perm)
			}
		}
	}
	for k := range readPosts {
		if !seen[k] {
			t.Errorf("%s is in readPosts but not a POST a guest may make", k)
		}
	}
	if reads < 100 || writes < 100 {
		t.Fatalf("the route table held %d reads and %d writes; the spec did not parse as expected", reads, writes)
	}
	t.Logf("guest over the route table: %d reads answered as a viewer's (%d of them refused to both), %d reads behind a non-read gate refused, %d writes refused", reads, refusedReads, selfReads, writes)

	// The lists answer for real, not only past the gate.
	for _, p := range []string{"/locations", "/auth/me", "/components", "/alarms"} {
		if code := statusOf(t, srv.URL, guest, http.MethodGet, p, nil); code != http.StatusOK {
			t.Errorf("GET %s as guest = %d, want 200", p, code)
		}
	}
	// And the guest's session still signs it in after every write was tried:
	// nothing it sent changed its password or revoked its session.
	if code := statusOf(t, srv.URL, guest, http.MethodGet, "/auth/me", nil); code != http.StatusOK {
		t.Errorf("GET /auth/me as guest after the writes = %d, want 200", code)
	}
}
