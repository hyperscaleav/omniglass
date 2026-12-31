// Package busca is the certificate authority (CA) of the bus: what encrypts
// the connection between the server and its outposts (#1250, ADR-1250).
//
// The server makes its own CA and signs its own bus certificates, so nobody
// handles a certificate file. An outpost learns the CA's fingerprint from its
// enrollment token, and trusts that CA and no other.
package busca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	// serverName is the one name every bus certificate carries and every
	// client asks for. The CA signs nothing but the bus's certificates and the
	// outposts' (which cannot stand for the bus), so the name proves nothing
	// more than the CA does, and a bus reached through a load balancer or a
	// tunnel needs no certificate for that address.
	serverName = "bus.omniglass.internal"

	caLife   = 10 * 365 * 24 * time.Hour
	leafLife = 90 * 24 * time.Hour
	// leafRenew is how long before its end a certificate is replaced.
	leafRenew = 30 * 24 * time.Hour
	// backdate lets a client whose clock is a little behind connect.
	backdate = 24 * time.Hour
)

// CA is the bus's certificate authority: its certificate and private key.
type CA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// New makes a CA.
func New(now time.Time) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("busca: make the CA key: %w", err)
	}
	tmpl, err := template("OmniGlass bus CA", now, caLife)
	if err != nil {
		return nil, err
	}
	tmpl.IsCA, tmpl.BasicConstraintsValid, tmpl.MaxPathLenZero = true, true, true
	tmpl.KeyUsage = x509.KeyUsageCertSign
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("busca: sign the CA: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("busca: read the CA back: %w", err)
	}
	return &CA{cert: cert, key: key}, nil
}

// Parse reads a CA from the two PEM blocks CertPEM and KeyPEM write.
func Parse(certPEM, keyPEM []byte) (*CA, error) {
	cert, err := parseCert(certPEM)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, errors.New("busca: the CA key is not PEM")
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("busca: read the CA key: %w", err)
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		return nil, errors.New("busca: the CA key is not the certificate's")
	}
	return &CA{cert: cert, key: key}, nil
}

// CertPEM is the CA's certificate, which is public.
func (c *CA) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw})
}

// KeyPEM is the CA's private key: seal it before storing it.
func (c *CA) KeyPEM() ([]byte, error) {
	der, err := x509.MarshalECPrivateKey(c.key)
	if err != nil {
		return nil, fmt.Errorf("busca: write the CA key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), nil
}

// Encode writes the CA, private key and all, as one line for an environment
// variable: how a lab hands its CA to its seed.
func (c *CA) Encode() (string, error) {
	key, err := c.KeyPEM()
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(c.CertPEM(), key...)), nil
}

// Decode reads what Encode wrote.
func Decode(s string) (*CA, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errors.New("busca: the CA is not base64")
	}
	_, key := pem.Decode(b)
	return Parse(b, key)
}

// ServerTLS is the bus listener's TLS. It signs a certificate on the first
// connection and replaces it before it ends, so a server can run for any time.
func (c *CA) ServerTLS(now func() time.Time) *tls.Config {
	var mu sync.Mutex
	var leaf *tls.Certificate
	var ends time.Time
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Asked for, not required: an outpost that is enrolling has none yet,
		// nor has the server's own client. Who may do what without one is the
		// bus's authentication to decide.
		ClientAuth: tls.RequestClientCert,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			mu.Lock()
			defer mu.Unlock()
			if leaf == nil || !now().Before(ends.Add(-leafRenew)) {
				l, err := c.signLeaf(now())
				if err != nil {
					return nil, err
				}
				leaf, ends = l, l.Leaf.NotAfter
			}
			return leaf, nil
		},
	}
}

func (c *CA) signLeaf(now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("busca: make the bus key: %w", err)
	}
	tmpl, err := template(serverName, now, leafLife)
	if err != nil {
		return nil, err
	}
	tmpl.DNSNames = []string{serverName}
	tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		return nil, fmt.Errorf("busca: sign the bus certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("busca: read the bus certificate back: %w", err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}, nil
}

func template(name string, now time.Time, life time.Duration) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("busca: make a serial number: %w", err)
	}
	return &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-backdate), NotAfter: now.Add(life),
	}, nil
}

func parseCert(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("busca: the CA certificate is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("busca: read the CA certificate: %w", err)
	}
	return cert, nil
}

// ClientTLS is the TLS of a client that trusts this CA and nothing else.
func ClientTLS(caPEM []byte) (*tls.Config, error) {
	cert, err := parseCert(caPEM)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, ServerName: serverName}, nil
}

// Trust is the NATS option every bus client connects with: TLS before
// anything else is said, trusting this CA alone. It holds on every reconnect,
// and whatever scheme the bus's URL is written with.
func Trust(caPEM []byte) nats.Option {
	return func(o *nats.Options) error {
		cfg, err := ClientTLS(caPEM)
		if err != nil {
			return err
		}
		if err := nats.Secure(cfg)(o); err != nil {
			return err
		}
		return nats.TLSHandshakeFirst()(o)
	}
}

// pinSep parts the token from the fingerprint: a token never holds a dot.
const pinSep = "."

// Fingerprint is the CA certificate's SHA-256, as an enrollment token carries it.
func Fingerprint(caPEM []byte) (string, error) {
	cert, err := parseCert(caPEM)
	if err != nil {
		return "", err
	}
	return fingerprint(cert), nil
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// EnrollmentToken is what an outpost is started with: its secret and the
// fingerprint of the CA it is to trust.
func EnrollmentToken(secret string, caPEM []byte) (string, error) {
	fp, err := Fingerprint(caPEM)
	if err != nil {
		return "", err
	}
	return secret + pinSep + fp, nil
}

// Enrollment is an enrollment token read apart.
type Enrollment struct {
	// Secret is the outpost's own: only its hash leaves the outpost before
	// the connection is encrypted.
	Secret      string
	fingerprint string
}

// ParseEnrollment reads an enrollment token. Its errors never quote the token.
func ParseEnrollment(token string) (Enrollment, error) {
	secret, fp, ok := strings.Cut(token, pinSep)
	if raw, err := base64.RawURLEncoding.DecodeString(fp); !ok || secret == "" || err != nil || len(raw) != sha256.Size {
		return Enrollment{}, errors.New("the enrollment token carries no fingerprint of the server's CA (one made by an earlier release, or cut short): enroll the outpost again and start it with the new token")
	}
	return Enrollment{Secret: secret, fingerprint: fp}, nil
}

// Verify returns the CA certificate in caPEM if it is the one the token was
// made for. Trust what it returns and never caPEM: whoever sent that may have
// put another certificate beside the right one.
func (e Enrollment) Verify(caPEM []byte) ([]byte, error) {
	cert, err := parseCert(caPEM)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(fingerprint(cert)), []byte(e.fingerprint)) != 1 {
		return nil, errors.New("the server's CA is not the one this enrollment token was made for: if the CA was replaced, enroll the outpost again; if not, something between the outpost and the server may be answering for it")
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), nil
}
