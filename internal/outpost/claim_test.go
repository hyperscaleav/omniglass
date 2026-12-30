package outpost_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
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

// TestAClaimTrustsOnlyTheCertificateItChecked: whoever answers a plain HTTP
// claim can lay two certificates out so that one is checked and the other
// trusted. However they are laid out, a bus under the other CA is refused.
func TestAClaimTrustsOnlyTheCertificateItChecked(t *testing.T) {
	t.Parallel()
	named := testCA(t)
	theirs, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", theirs.ServerTLS(time.Now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = c.(*tls.Conn).Handshake(); _ = c.Close() }()
		}
	}()
	r, a := string(named), string(theirs.CertPEM())
	for layout, sent := range map[string]string{
		"a space, theirs last": " " + r + a, "a tab, theirs last": "\t" + r + a, "theirs last": r + a,
		"theirs first": a + r, "a space, theirs first": " " + a + r, "text between": r + "x" + a,
	} {
		url, _ := claimServer(t, map[string]string{"nats_url": "tls://" + ln.Addr().String(), "username": "edge-hq", "ca_certificate": sent})
		creds, err := outpost.Claim(context.Background(), url, "edge-hq", enrollmentUnder(t, "ogp_enroll", named))
		if err != nil {
			continue // refused is as good
		}
		cfg, err := busca.ClientTLS(creds.CACert)
		if err != nil {
			t.Fatalf("%s: %v", layout, err)
		}
		if c, err := tls.Dial("tcp", ln.Addr().String(), cfg); err == nil {
			_ = c.Close()
			t.Errorf("%s: the outpost trusts a bus under a CA its token does not name", layout)
		}
	}
}
