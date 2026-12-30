package outpost_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/nettest"
	"github.com/hyperscaleav/omniglass/internal/outpost"
)

// A server URL can carry a user:password, and a claim that fails names the URL
// it was sent to. outpost run prints that error and sim run logs it on every retry
// while its server is still coming up, so a password in OMNIGLASS_SERVER
// reached the screen and the container logs (#979's review).

// TestAnUnreachableClaimNeverEchoesTheServersPassword: net/http masks the
// password in its own error, but the claim wrapped the raw URL around it.
func TestAnUnreachableClaimNeverEchoesTheServersPassword(t *testing.T) {
	t.Parallel()
	server := "http://operator:hunter2@" + nettest.RefusedAddr(t)
	_, err := outpost.Claim(context.Background(), server, "edge-hq", enrollmentUnder(t, "ogp_enroll", testCA(t)))
	if err == nil {
		t.Fatal("a claim to a refused address succeeded")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the claim error %q carries the server's password", err)
	}
}

// TestAMalformedClaimURLNeverEchoesItsPassword: a password with a reserved
// character does not parse, and the parser's error quotes the whole URL.
func TestAMalformedClaimURLNeverEchoesItsPassword(t *testing.T) {
	t.Parallel()
	_, err := outpost.Claim(context.Background(), "https://operator:hunter2@omniglass.example:80a", "edge-hq", enrollmentUnder(t, "ogp_enroll", testCA(t)))
	if err == nil {
		t.Fatal("a claim to an unparseable server URL succeeded")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the claim error %q carries the server's password", err)
	}
}

// TestAMisreadClaimPasswordIsNeverShown: a password the parser misreads
// without failing landed in the dial error whole, and sim run logged it on
// every retry (#979's review).
func TestAMisreadClaimPasswordIsNeverShown(t *testing.T) {
	t.Parallel()
	addr := nettest.RefusedAddr(t)
	for _, server := range []string{"http://operator:/abcSECRET@" + addr, "operator:abcSECRET@" + addr} {
		_, err := outpost.Claim(context.Background(), server, "edge-hq", enrollmentUnder(t, "ogp_enroll", testCA(t)))
		if err == nil {
			t.Fatalf("a claim to a misread server URL succeeded")
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the claim error %q carries the server's password", err)
		}
	}
}

// claimServer answers a claim with reply and keeps the bodies it was sent.
func claimServer(t *testing.T, reply map[string]string) (url string, sent *string) {
	t.Helper()
	sent = new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*sent += string(b)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, sent
}

// TestAClaimSendsNoSecret: the claim may run over plain HTTP, and the secret in
// the token is the outpost's bus password, so only its hash is sent (#1250).
func TestAClaimSendsNoSecret(t *testing.T) {
	t.Parallel()
	ca := testCA(t)
	url, sent := claimServer(t, map[string]string{"nats_url": "tls://bus:4222", "username": "edge-hq", "ca_certificate": string(ca)})
	creds, err := outpost.Claim(context.Background(), url, "edge-hq", enrollmentUnder(t, "ogp_enroll", ca))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(*sent, "ogp_enroll") {
		t.Errorf("the claim sent the secret: %s", *sent)
	}
	if creds.Password != "ogp_enroll" || creds.Username != "edge-hq" || creds.NatsURL != "tls://bus:4222" || string(creds.CACert) != string(ca) {
		t.Errorf("credentials = %+v", creds)
	}
}

// TestAClaimRefusesACATheTokenDoesNotName: whoever answers a plain HTTP claim
// could hand over a CA of their own, and read the bus with it.
func TestAClaimRefusesACATheTokenDoesNotName(t *testing.T) {
	t.Parallel()
	url, _ := claimServer(t, map[string]string{"nats_url": "tls://evil:4222", "username": "edge-hq", "ca_certificate": string(testCA(t))})
	_, err := outpost.Claim(context.Background(), url, "edge-hq", enrollmentUnder(t, "ogp_enroll", testCA(t)))
	if !errors.Is(err, outpost.ErrClaimRejected) || !strings.Contains(err.Error(), "enroll the outpost again") {
		t.Fatalf("err = %v, want a refusal that says what to do", err)
	}
}

// TestAClaimRefusesASecondCertificateInOneReply: a space before the first
// block hides it from the TLS client's PEM reader, so a reply holding the real
// CA and then another would pass the pin and be trusted for the other one.
func TestAClaimRefusesASecondCertificateInOneReply(t *testing.T) {
	t.Parallel()
	ca := testCA(t)
	url, _ := claimServer(t, map[string]string{"nats_url": "tls://evil:4222", "username": "edge-hq", "ca_certificate": " " + string(ca) + string(testCA(t))})
	creds, err := outpost.Claim(context.Background(), url, "edge-hq", enrollmentUnder(t, "ogp_enroll", ca))
	if !errors.Is(err, outpost.ErrClaimRejected) {
		t.Fatalf("err = %v with CA %q, want a refusal", err, creds.CACert)
	}
}

// TestATokenFromBeforeTLSSendsNothing: an outpost started with an old token has
// no way to check the server, so it stops before it calls.
func TestATokenFromBeforeTLSSendsNothing(t *testing.T) {
	t.Parallel()
	url, sent := claimServer(t, nil)
	_, err := outpost.Claim(context.Background(), url, "edge-hq", "ogp_enroll")
	if !errors.Is(err, outpost.ErrClaimRejected) || !strings.Contains(err.Error(), "enroll the outpost again") {
		t.Fatalf("err = %v, want a refusal that says what to do", err)
	}
	if *sent != "" {
		t.Errorf("it still sent %s", *sent)
	}
}
