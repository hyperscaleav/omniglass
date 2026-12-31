package busca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
)

// SignOutpost signs a certificate for the outpost called name, over the key in
// the request (a PKCS #10 request in DER). Only the key is taken from the
// request: the name is the one the server knows the caller by, never one the
// caller wrote. It returns the certificate in PEM and the key's hash.
func (c *CA) SignOutpost(request []byte, name string, now time.Time) (certPEM []byte, keyHash string, err error) {
	req, err := x509.ParseCertificateRequest(request)
	if err != nil {
		return nil, "", fmt.Errorf("busca: read the certificate request: %w", err)
	}
	if err := req.CheckSignature(); err != nil {
		return nil, "", fmt.Errorf("busca: the certificate request is not signed by its own key: %w", err)
	}
	key, ok := req.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, "", errors.New("busca: an outpost's key is ECDSA P-256")
	}
	tmpl, err := template(name, now, leafLife)
	if err != nil {
		return nil, "", err
	}
	tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, key, c.key)
	if err != nil {
		return nil, "", fmt.Errorf("busca: sign the outpost's certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, "", fmt.Errorf("busca: read the outpost's certificate back: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), KeyHash(cert), nil
}

// VerifyOutpost is the outpost a connection's client certificate names, and the
// hash of its key. The handshake has proved the client holds that key; whether
// the key is still the outpost's is the store's to say.
func (c *CA) VerifyOutpost(state *tls.ConnectionState, now time.Time) (name, keyHash string, err error) {
	if state == nil || len(state.PeerCertificates) == 0 {
		return "", "", errors.New("busca: the client showed no certificate")
	}
	cert := state.PeerCertificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(c.cert)
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots: roots, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return "", "", fmt.Errorf("busca: the client's certificate: %w", err)
	}
	return cert.Subject.CommonName, KeyHash(cert), nil
}

// KeyHash is the SHA-256, in hex, of a certificate's public key. It stays the
// same when a certificate is renewed over the same key.
func KeyHash(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// RenewDue reports whether a certificate should be renewed by now.
func RenewDue(cert *x509.Certificate, now time.Time) bool {
	return !now.Before(cert.NotAfter.Add(-leafRenew))
}

// Present is the NATS option an outpost shows its certificate with, given after
// Trust. It asks for the certificate at every handshake, so a renewed one is
// used from the next reconnect.
func Present(certificate func() *tls.Certificate) nats.Option {
	return func(o *nats.Options) error {
		if o.TLSConfig == nil {
			return errors.New("busca: Present comes after Trust")
		}
		o.TLSConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return certificate(), nil
		}
		return nil
	}
}
