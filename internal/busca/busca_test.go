package busca

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func mustNew(t *testing.T, now time.Time) *CA {
	t.Helper()
	ca, err := New(now)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

// handshake dials server with client over a pipe and returns the client's error.
func handshake(server, client *tls.Config) error {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { _ = tls.Server(a, server).Handshake() }()
	_ = b.SetDeadline(time.Now().Add(time.Second))
	return tls.Client(b, client).Handshake()
}

func clientFor(t *testing.T, ca *CA, now func() time.Time) *tls.Config {
	t.Helper()
	c, err := ClientTLS(ca.CertPEM())
	if err != nil {
		t.Fatal(err)
	}
	c.Time = now
	return c
}

func at(tm time.Time) func() time.Time { return func() time.Time { return tm } }

func TestAClientTrustsOnlyItsOwnCA(t *testing.T) {
	ca, other := mustNew(t, t0), mustNew(t, t0)
	if err := handshake(ca.ServerTLS(at(t0)), clientFor(t, ca, at(t0))); err != nil {
		t.Fatalf("the right CA: %v", err)
	}
	err := handshake(other.ServerTLS(at(t0)), clientFor(t, ca, at(t0)))
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Fatalf("a server under another CA: %v, want an unknown authority", err)
	}
}

func TestACAReadBackSignsForTheSameClients(t *testing.T) {
	ca := mustNew(t, t0)
	key, err := ca.KeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(ca.CertPEM(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := handshake(back.ServerTLS(at(t0)), clientFor(t, ca, at(t0))); err != nil {
		t.Fatal(err)
	}
	line, err := ca.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if d, err := Decode(line); err != nil || string(d.CertPEM()) != string(ca.CertPEM()) {
		t.Errorf("decoded: %v, want the same CA", err)
	}
	if _, err := Parse(mustNew(t, t0).CertPEM(), key); err == nil {
		t.Fatal("a key was read with another CA's certificate")
	}
}

// A server that runs for longer than its certificate lasts makes a new one, so
// no restart is needed for an outpost to connect.
func TestALongRunningServerRenewsItsCertificate(t *testing.T) {
	ca := mustNew(t, t0)
	now := t0
	srv := ca.ServerTLS(func() time.Time { return now })
	serial := func() string {
		c, err := srv.GetCertificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return leaf.SerialNumber.String()
	}
	first := serial()
	now = t0.Add(time.Hour)
	if serial() != first {
		t.Error("a fresh certificate was replaced")
	}
	now = t0.Add(leafLife + 24*time.Hour)
	if serial() == first {
		t.Error("an expired certificate was served again")
	}
	if err := handshake(srv, clientFor(t, ca, at(now))); err != nil {
		t.Fatalf("after the renewal: %v", err)
	}
}

func TestEnrollmentTokenCarriesTheFingerprint(t *testing.T) {
	ca := mustNew(t, t0)
	joined, err := EnrollmentToken("ogp_ab_c-d_e", ca.CertPEM())
	if err != nil {
		t.Fatal(err)
	}
	e, err := ParseEnrollment(joined)
	if err != nil {
		t.Fatal(err)
	}
	if e.Secret != "ogp_ab_c-d_e" {
		t.Errorf("secret = %q", e.Secret)
	}
	if err := e.Check(ca.CertPEM()); err != nil {
		t.Errorf("its own CA: %v", err)
	}
	if err := e.Check(mustNew(t, t0).CertPEM()); err == nil {
		t.Error("another CA passed the check")
	}
	if err := e.Check([]byte("nonsense")); err == nil {
		t.Error("no certificate at all passed the check")
	}
}

// The pin check and the TLS client read one certificate or none: anything
// beside the one block could be read by one of them and not the other.
func TestOnlyOneCertificateAndNothingElseIsRead(t *testing.T) {
	ca := mustNew(t, t0)
	joined, err := EnrollmentToken("ogp_ab_cd", ca.CertPEM())
	if err != nil {
		t.Fatal(err)
	}
	e, err := ParseEnrollment(joined)
	if err != nil {
		t.Fatal(err)
	}
	own, other := string(ca.CertPEM()), string(mustNew(t, t0).CertPEM())
	broken := "-----BEGIN CERTIFICATE-----\n!\n-----END CERTIFICATE-----\n"
	for name, in := range map[string]string{
		"a space before":             " " + own,
		"text before":                "hello\n" + own,
		"a broken block before":      broken + own,
		"text after":                 own + "hello",
		"a blank line after":         own + "\n",
		"a second certificate":       own + other,
		"a hidden first certificate": " " + own + other,
		"a header":                   strings.Replace(own, "-----\n", "-----\nProc-Type: 4\n\n", 1),
	} {
		if err := e.Check([]byte(in)); err == nil {
			t.Errorf("%s: passed the check", name)
		}
		if _, err := ClientTLS([]byte(in)); err == nil {
			t.Errorf("%s: a client trusted it", name)
		}
	}
}

func TestATokenWithNoFingerprintSaysToEnrollAgain(t *testing.T) {
	for _, tok := range []string{"", "ogp_ab_cd", "ogp_ab_cd.", ".abc", "ogp_ab_cd.short", "a.b.c"} {
		_, err := ParseEnrollment(tok)
		if err == nil || !strings.Contains(err.Error(), "enroll the outpost again") {
			t.Errorf("%q: %v", tok, err)
		}
		if err != nil && strings.Contains(err.Error(), "ogp_ab_cd") {
			t.Errorf("the error quotes the token: %v", err)
		}
	}
}
