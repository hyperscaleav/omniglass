package sim

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A credential-free request to a gated face is the outpost's reachability
// probe being challenged, not a credential the component turned down (#2867): the
// observation counts it challenged. A request that carried the face's
// credential and was turned down is refused, the figure a credential
// regression would move.

func TestHTTPObservationSplitsChallengedFromRefused(t *testing.T) {
	basic := HTTPAuth{Mode: HTTPAuthBasic, User: "admin", Password: "kestrel"}
	header := HTTPAuth{Mode: HTTPAuthHeader, HeaderName: "X-Key", APIKey: "right"}
	digest := HTTPAuth{Mode: HTTPAuthDigest, User: "admin", Password: "kestrel", Realm: "r"}
	bearer := HTTPAuth{Mode: HTTPAuthBearer, APIKey: "right"}
	query := HTTPAuth{Mode: HTTPAuthQuery, QueryName: "k", APIKey: "right"}
	cases := []struct {
		name          string
		auth          HTTPAuth
		prep          func(*http.Request)
		wantChallenge int64
		wantRefused   int64
		wantCredRef   int64
	}{
		{"basic with no credential", basic, nil, 1, 0, 0},
		{"basic with a wrong password", basic, func(r *http.Request) { r.SetBasicAuth("admin", "nope") }, 0, 1, 1},
		{"header with no key", header, nil, 1, 0, 0},
		{"header with a wrong key", header, func(r *http.Request) { r.Header.Set("X-Key", "wrong") }, 0, 1, 1},
		{"header whose key rides the wrong header", header, func(r *http.Request) { r.Header.Set("X-API-Key", "wrong") }, 1, 0, 0},
		{"digest with no credential", digest, nil, 1, 0, 0},
		{"digest with a wrong answer", digest, func(r *http.Request) {
			r.Header.Set("Authorization", `Digest username="admin", realm="r", nonce="x", uri="/", algorithm=MD5, qop=auth, nc=00000001, cnonce="c", response="bad"`)
		}, 0, 1, 1},
		{"bearer with no token", bearer, nil, 1, 0, 0},
		{"bearer with a wrong token", bearer, func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }, 0, 1, 1},
		{"query with no key", query, nil, 1, 0, 0},
		{"query with a wrong key", query, func(r *http.Request) { r.URL.RawQuery = "k=wrong" }, 0, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := newAuthComponent(t, tc.auth)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.prep != nil {
				tc.prep(req)
			}
			rec := httptest.NewRecorder()
			dev.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			c := dev.Observed("http")
			if c.Challenged != tc.wantChallenge || c.Refused != tc.wantRefused || c.Received != 1 {
				t.Fatalf("challenged %d refused %d received %d, want %d %d 1", c.Challenged, c.Refused, c.Received, tc.wantChallenge, tc.wantRefused)
			}
			if got := dev.HTTPCredentialRefusals(); got != tc.wantCredRef {
				t.Fatalf("HTTPCredentialRefusals = %d, want %d", got, tc.wantCredRef)
			}
		})
	}
}

// A right answer under a nonce the face no longer holds is the protocol asking
// again (stale=true), not a credential turned down: challenged.
func TestStaleDigestNonceCountsChallenged(t *testing.T) {
	dev := newAuthComponent(t, HTTPAuth{Mode: HTTPAuthDigest, User: "admin", Password: "kestrel", Realm: "r"})
	hx := func(s string) string { h := md5.New(); h.Write([]byte(s)); return hex.EncodeToString(h.Sum(nil)) }
	nonce, nc, cnonce := "not-the-current-nonce", "00000001", "c"
	resp := hx(hx("admin:r:kestrel") + ":" + nonce + ":" + nc + ":" + cnonce + ":auth:" + hx("GET:/"))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", fmt.Sprintf(`Digest username="admin", realm="r", nonce=%q, uri="/", algorithm=MD5, qop=auth, nc=%s, cnonce=%q, response=%q`, nonce, nc, cnonce, resp))
	rec := httptest.NewRecorder()
	dev.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "stale=true") {
		t.Fatalf("want a stale challenge, got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	if c := dev.Observed("http"); c.Challenged != 1 || c.Refused != 0 {
		t.Fatalf("a stale nonce observed %+v, want challenged 1 refused 0", c)
	}
}

// Challenged settles like any outcome: it is one of the request's settled
// outcomes, so received less settled stays zero.
func TestChallengedCountsAsSettled(t *testing.T) {
	c := ObservationCounters{Received: 3, Answered: 1, Refused: 1, Challenged: 1}
	if c.Settled() != 3 {
		t.Fatalf("Settled = %d, want 3", c.Settled())
	}
	if c.Outcome(OutcomeChallenged) != 1 {
		t.Fatalf("Outcome(challenged) = %d, want 1", c.Outcome(OutcomeChallenged))
	}
}
