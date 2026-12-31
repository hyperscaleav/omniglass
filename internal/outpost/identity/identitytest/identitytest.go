// Package identitytest signs a test's own bus client in as an outpost.
package identitytest

import (
	"context"
	"sync"
	"testing"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
)

var (
	mu   sync.Mutex
	held = map[string]*identity.Identity{}
	dirs = map[string]string{}
)

// Identity is the certificate of the outpost called name. The first call uses
// the token up, and later ones, on any server under the same CA, get the same
// identity back. It is kept in Dir, so an outpost started there has it too.
func Identity(t testing.TB, natsURL string, caPEM []byte, name, secret string) *identity.Identity {
	t.Helper()
	dir := Dir(t, secret)
	mu.Lock()
	defer mu.Unlock()
	key := string(caPEM) + name + "\x00" + secret
	if id := held[key]; id != nil {
		return id
	}
	id, err := identity.Open(dir, name, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Enroll(context.Background(), natsURL, caPEM); err != nil {
		t.Fatalf("enroll %s: %v", name, err)
	}
	held[key] = id
	return id
}

// Login is what the outpost called name connects to the bus at natsURL with,
// in place of nats.UserInfo and given after busca.Trust.
func Login(t testing.TB, natsURL string, caPEM []byte, name, secret string) nats.Option {
	t.Helper()
	id := Identity(t, natsURL, caPEM, name, secret)
	return func(o *nats.Options) error {
		o.User = name
		return busca.Present(id.Certificate)(o)
	}
}

// Dir is a folder for the outpost started with token to keep its certificate
// in: the same one each time a test starts that outpost.
func Dir(t testing.TB, token string) string {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	key := t.Name() + "\x00" + token
	if dirs[key] == "" {
		dirs[key] = t.TempDir()
	}
	return dirs[key]
}
