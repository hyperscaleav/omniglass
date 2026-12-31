package busca_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
)

func outpostCert(t *testing.T, ca *busca.CA, name string, now time.Time) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// The request names another outpost, which must count for nothing.
	req, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "someone-else"}, DNSNames: []string{"bus.omniglass.internal"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, hash, err := ca.SignOutpost(req, name, now)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if hash != busca.KeyHash(cert) {
		t.Error("the hash is not the certificate's key's")
	}
	return cert
}

func shown(certs ...*x509.Certificate) *tls.ConnectionState {
	return &tls.ConnectionState{PeerCertificates: certs}
}

func TestAnOutpostsCertificateNamesItAndNothingElse(t *testing.T) {
	t.Parallel()
	now := time.Now()
	ca, err := busca.New(now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := busca.New(now)
	if err != nil {
		t.Fatal(err)
	}
	cert := outpostCert(t, ca, "edge-1", now)
	if name, _, err := ca.VerifyOutpost(shown(cert), now); err != nil || name != "edge-1" {
		t.Errorf("name = %q (%v), want edge-1", name, err)
	}
	if len(cert.DNSNames) != 0 || cert.IsCA {
		t.Errorf("the certificate took names or powers from the request: %v, CA %t", cert.DNSNames, cert.IsCA)
	}
	// It cannot stand for the bus.
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.CertPEM())
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
		t.Error("an outpost's certificate passes for the bus's")
	}
	// Nor can the bus's stand for an outpost.
	bus, err := ca.ServerTLS(time.Now).GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	for what, state := range map[string]*tls.ConnectionState{
		"no connection state": nil, "no certificate": shown(), "another CA's": shown(outpostCert(t, other, "edge-1", now)),
		"the bus's own": shown(bus.Leaf),
	} {
		if name, _, err := ca.VerifyOutpost(state, now); err == nil {
			t.Errorf("%s: signed in as %q", what, name)
		}
	}
	if _, _, err := ca.VerifyOutpost(shown(cert), cert.NotAfter.Add(time.Second)); err == nil {
		t.Error("a certificate that has ended still holds")
	}
	if busca.RenewDue(cert, now) || !busca.RenewDue(cert, cert.NotAfter.Add(-29*24*time.Hour)) {
		t.Error("a certificate is renewed in its last 30 days, and not before")
	}
}

func TestOnlyAGoodRequestIsSigned(t *testing.T) {
	t.Parallel()
	ca, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := append([]byte{}, req...)
	unsigned[len(unsigned)-1] ^= 1
	weak, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaReq, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, weak)
	if err != nil {
		t.Fatal(err)
	}
	for what, b := range map[string][]byte{"nothing": nil, "not signed by its key": unsigned, "another kind of key": rsaReq} {
		if _, _, err := ca.SignOutpost(b, "edge-1", time.Now()); err == nil {
			t.Errorf("%s was signed", what)
		}
	}
}
