package bus_test

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
)

// forgeOver is a certificate in name, over id's key, signed by ca.
func forgeOver(t *testing.T, ca *busca.CA, id *identity.Identity, name string) []byte {
	t.Helper()
	req, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, id.Certificate().PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := ca.SignOutpost(req, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(cert)
	return block.Bytes
}

// presentAlways shows cert whatever CAs the server says it accepts.
func presentAlways(cert *tls.Certificate) nats.Option {
	return busca.Present(func() *tls.Certificate { return cert })
}
