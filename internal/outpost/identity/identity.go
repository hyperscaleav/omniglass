// Package identity is an outpost's certificate and the key it is for: how the
// outpost gets one with its enrollment token, keeps it in a folder, and renews
// it (#1250, ADR-1250).
//
// The key is made here and never leaves the outpost's machine.
package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
)

// ErrRefused is a request for a certificate the server answered and will not
// sign, as opposed to one that failed and may work later.
var ErrRefused = errors.New("outpost: certificate refused")

// ErrUnsaved is a certificate the server signed and the outpost holds, that its
// folder would not take. SaveHeld offers it again.
var ErrUnsaved = errors.New("outpost: the certificate is held but not saved")

// ErrNone is a folder that holds no certificate to sign in with.
var ErrNone = errors.New("outpost: no certificate is kept")

const (
	requestTimeout = 15 * time.Second
	suffix         = ".json"
	// halfWritten is how long a file that cannot be read is given: another
	// process may be writing it.
	halfWritten = 2 * time.Second
)

// errDamaged is an identity file that was read and makes no sense.
var errDamaged = errors.New("outpost: the kept identity is damaged")

// file is what the folder keeps, one for each outpost and enrollment token.
type file struct {
	Key         string `json:"key"`
	Certificate string `json:"certificate,omitempty"`
	// CA and NatsURL are what the claim gave, so an outpost whose token was
	// taken away from it can still start.
	CA      string `json:"ca,omitempty"`
	NatsURL string `json:"nats_url,omitempty"`
}

// Identity is one outpost's key and, once it has enrolled, its certificate.
type Identity struct {
	path string // empty keeps it in memory alone
	// name and secret are the outpost's, and its token's when it was started
	// with one.
	name, secret string
	key          *ecdsa.PrivateKey

	mu   sync.Mutex
	kept file
	cert *tls.Certificate
	// unsaved is a kept the folder would not take: a restart would not find it.
	unsaved bool
}

// Open is the identity of the outpost called name for the enrollment token with
// this secret: the one dir
// keeps, or a new key, kept before anything is asked of the server, so a reply
// that is lost can be asked for again with the same key. Two processes on one
// folder (an outpost and the simulator beside it) end with the same key. An
// empty dir keeps it in memory, for as long as the process runs.
func Open(dir, name, secret string) (*Identity, error) {
	id, err := open(dir, name, secret)
	if err != nil {
		return nil, err
	}
	id.name, id.secret = name, secret
	return id, nil
}

func open(dir, name, secret string) (*Identity, error) {
	if dir == "" {
		return newIdentity("")
	}
	if err := makeFolder(dir); err != nil {
		return nil, fmt.Errorf("outpost: make the identity folder (--identity-dir): %w", err)
	}
	path := filepath.Join(dir, name+"."+hex.EncodeToString(auth.HashToken(secret))[:16]+suffix)
	for deadline := time.Now().Add(halfWritten); ; time.Sleep(50 * time.Millisecond) {
		id, err := load(path)
		if err == nil {
			return id, nil
		}
		if errors.Is(err, errDamaged) {
			if time.Now().Before(deadline) {
				continue
			}
			// Cut short by a crash before it was ever used: start over.
			if err := os.Remove(path); err != nil {
				return nil, fmt.Errorf("outpost: replace a damaged identity: %w", err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			// The key may be there and well: never replace what could not be read.
			return nil, err
		}
		if id, err = newIdentity(path); err != nil {
			return nil, err
		}
		if err = id.create(); err == nil {
			return id, nil
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
}

// Kept is the identity dir holds for the outpost called name, started without a
// token.
func Kept(dir, name string) (*Identity, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("outpost: read the identity folder: %w", err)
	}
	var found *Identity
	var at time.Time
	for _, e := range entries {
		if !isOf(e.Name(), name) {
			continue
		}
		id, err := load(filepath.Join(dir, e.Name()))
		if err != nil && !errors.Is(err, errDamaged) {
			return nil, err
		}
		if err != nil || id.cert == nil {
			continue
		}
		if found == nil || id.cert.Leaf.NotBefore.After(at) {
			found, at = id, id.cert.Leaf.NotBefore
		}
	}
	if found == nil {
		return nil, fmt.Errorf("%w in %s: start the outpost with its enrollment token", ErrNone, dir)
	}
	found.name = name
	return found, nil
}

// isOf reports whether a file in the folder is an identity of the outpost
// called name. An outpost's name has no dot in it.
func isOf(filename, name string) bool {
	return strings.HasPrefix(filename, name+".") && strings.HasSuffix(filename, suffix)
}

func newIdentity(path string) (*Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("outpost: make its key: %w", err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("outpost: write its key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	return &Identity{path: path, key: key, kept: file{Key: string(keyPEM)}}, nil
}

func load(path string) (*Identity, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("outpost: read its identity: %w", err)
	}
	id := &Identity{path: path}
	if err := json.Unmarshal(b, &id.kept); err != nil {
		return nil, fmt.Errorf("%w: %w", errDamaged, err)
	}
	block, _ := pem.Decode([]byte(id.kept.Key))
	if block == nil {
		return nil, fmt.Errorf("%w: its key is not PEM", errDamaged)
	}
	if id.key, err = x509.ParseECPrivateKey(block.Bytes); err != nil {
		return nil, fmt.Errorf("%w: %w", errDamaged, err)
	}
	if id.kept.Certificate != "" {
		if id.cert, err = id.pair(id.kept.Certificate); err != nil {
			return nil, fmt.Errorf("%w: %w", errDamaged, err)
		}
	}
	return id, nil
}

// create writes a new identity's file and fails if one is there already.
func (i *Identity) create() error {
	b, err := json.Marshal(i.kept)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(i.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("outpost: keep its key: %w", err)
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close(), ownAs(i.path, filepath.Dir(i.path))); err != nil {
		_ = os.Remove(i.path)
		return fmt.Errorf("outpost: keep its key: %w", err)
	}
	return nil
}

// save replaces the file whole, so a reader never finds half of it.
func (i *Identity) save(kept file) error {
	if i.path == "" {
		return nil
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(i.path), "writing-*") // made 0600
	if err != nil {
		return fmt.Errorf("outpost: keep its certificate: %w", err)
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close(), ownAs(f.Name(), i.path)); err == nil {
		err = os.Rename(f.Name(), i.path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("outpost: keep its certificate: %w", err)
	}
	return nil
}

// pair is the certificate with this identity's key, refused if it is for
// another key.
func (i *Identity) pair(certPEM string) (*tls.Certificate, error) {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, errors.New("outpost: its certificate is not PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("outpost: read its certificate: %w", err)
	}
	if !i.key.PublicKey.Equal(leaf.PublicKey) {
		return nil, errors.New("outpost: its certificate is for another key")
	}
	return &tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: i.key, Leaf: leaf}, nil
}

// Certificate is the certificate the outpost holds now, nil before it enrolls.
func (i *Identity) Certificate() *tls.Certificate {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.cert
}

// Usable reports whether it holds a certificate that has not ended.
func (i *Identity) Usable(now time.Time) bool {
	c := i.Certificate()
	return c != nil && now.Before(c.Leaf.NotAfter)
}

// Where is the bus's address and CA as last kept.
func (i *Identity) Where() (natsURL string, caPEM []byte) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.kept.NatsURL, []byte(i.kept.CA)
}

// KeepWhere keeps the bus's address and CA beside the certificate.
func (i *Identity) KeepWhere(natsURL string, caPEM []byte) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.kept.NatsURL == natsURL && i.kept.CA == string(caPEM) {
		return nil
	}
	next := i.kept
	next.NatsURL, next.CA = natsURL, string(caPEM)
	if err := i.save(next); err != nil {
		return err
	}
	i.kept, i.unsaved = next, false
	return nil
}

// SaveHeld saves a certificate the folder would not take when it came (#1250),
// so a restart finds it. It does nothing when what is held is saved.
func (i *Identity) SaveHeld() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.unsaved {
		return nil
	}
	if err := i.save(i.kept); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsaved, err)
	}
	i.unsaved = false
	return nil
}

// Enroll trades the secret Open was given for a certificate. The secret is
// sent inside a connection that trusts caPEM alone. The server lets one key use
// a token, so asking again with this identity works and another's is refused.
func (i *Identity) Enroll(ctx context.Context, natsURL string, caPEM []byte) error {
	name, secret := i.name, i.secret
	if secret == "" {
		return fmt.Errorf("%w: the outpost was started without its enrollment token", ErrRefused)
	}
	nc, err := nats.Connect(natsURL, busca.Trust(caPEM), nats.UserInfo(name, secret),
		nats.CustomInboxPrefix(collection.EnrollInboxPrefix(name)),
		nats.Name("omniglass-enroll-"+name), nats.NoReconnect(), nats.Timeout(requestTimeout))
	if err != nil {
		return fmt.Errorf("outpost: connect to enroll at %s: %w", natsURL, err)
	}
	defer nc.Close()
	return i.ask(ctx, nc, collection.EnrollSubject(name), secret)
}

// Renew asks for a certificate that lasts longer, over the outpost's own
// connection. The key stays the same.
func (i *Identity) Renew(ctx context.Context, nc *nats.Conn) error {
	return i.ask(ctx, nc, collection.RenewSubject(i.name), "")
}

func (i *Identity) ask(ctx context.Context, nc *nats.Conn, subject, secret string) error {
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, i.key)
	if err != nil {
		return fmt.Errorf("outpost: ask for a certificate: %w", err)
	}
	body, err := json.Marshal(collection.CertificateRequest{Request: der, Secret: secret})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	msg, err := nc.RequestWithContext(ctx, subject, body)
	if err != nil {
		return fmt.Errorf("outpost: ask for a certificate: %w", err)
	}
	var reply collection.CertificateReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return fmt.Errorf("outpost: read the server's answer: %w", err)
	}
	switch {
	case reply.Refused != "":
		return fmt.Errorf("%w: %s", ErrRefused, reply.Refused)
	case reply.Certificate == "":
		return fmt.Errorf("outpost: the server could not sign a certificate: %s", reply.Failed)
	}
	cert, err := i.pair(reply.Certificate)
	if err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	next := i.kept
	next.Certificate = reply.Certificate
	// Held even if it cannot be kept: the outpost runs on, and SaveHeld offers
	// it to the folder again.
	i.cert, i.kept = cert, next
	if err := i.save(next); err != nil {
		i.unsaved = true
		return fmt.Errorf("%w: %w", ErrUnsaved, err)
	}
	i.unsaved = false
	return nil
}

// Forget removes the identities of this outpost's earlier tokens. Another
// outpost's, in the same folder, are left alone.
func (i *Identity) Forget() {
	if i.path == "" {
		return
	}
	dir := filepath.Dir(i.path)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if p := filepath.Join(dir, e.Name()); p != i.path && isOf(e.Name(), i.name) {
			_ = os.Remove(p)
		}
	}
}
