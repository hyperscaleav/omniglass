package bus_test

import (
	"bytes"
	"context"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

func newBusCA(t *testing.T) *busca.CA {
	t.Helper()
	ca, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

const (
	wireToken  = "outpost-secret-on-the-wire"
	wireDevice = "device-password-on-the-wire"
)

// secretStore is a database whose one outpost's worklist holds a device
// password.
type secretStore struct{ *storage.PG }

func (secretStore) AuthenticateOutpost(context.Context, string, string) (bool, error) {
	return true, nil
}

func (secretStore) UseEnrollmentToken(context.Context, string, string, string) error { return nil }

func (secretStore) OutpostKeyHolds(context.Context, string, string) (bool, error) { return true, nil }

func (secretStore) OutpostWorklist(context.Context, string) (storage.Worklist, error) {
	return storage.Worklist{Tasks: []storage.WorklistTask{{ID: "t-1", Transport: "ssh", EndpointParams: []byte(`{}`), Spec: []byte(`{}`), Secrets: map[string]map[string]string{"login": {"password": wireDevice}}}}}, nil
}

// wiretap passes connections on to upstream and keeps every byte.
type wiretap struct {
	addr string
	mu   sync.Mutex
	buf  bytes.Buffer
}

func (w *wiretap) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *wiretap) seen() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func tap(t *testing.T, upstream string) *wiretap {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	w := &wiretap{addr: ln.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", upstream)
			if err != nil {
				_ = c.Close()
				return
			}
			go func() { _, _ = io.Copy(up, io.TeeReader(c, w)); _ = up.Close() }()
			go func() { _, _ = io.Copy(c, io.TeeReader(up, w)); _ = c.Close() }()
		}
	}()
	return w
}

// TestTheBusSendsNothingInTheClear is #1250: an outpost pulls a worklist that
// holds a device password, and someone reading the network between them finds
// neither it, nor the outpost's own secret, nor any NATS message at all.
func TestTheBusSendsNothingInTheClear(t *testing.T) {
	t.Parallel()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, secretStore{r.gw})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	w := tap(t, srv.Addr().String())

	// The URL's scheme does not decide it: one written nats:// is encrypted too.
	nc, err := nats.Connect("nats://"+w.addr, busca.Trust(srv.CACert()), identitytest.Login(t, "nats://"+w.addr, srv.CACert(), "edge-1", wireToken),
		nats.CustomInboxPrefix(collection.InboxPrefix("edge-1")))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	reply, err := nc.Request(collection.WorklistSubject("edge-1"), nil, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reply.Data), wireDevice) {
		t.Fatalf("the worklist carries no device password, so this proves nothing: %.300s", reply.Data)
	}
	wire := w.seen()
	if wire == "" {
		t.Fatal("the tap saw nothing")
	}
	for _, s := range []string{wireToken, wireDevice, "INFO {", "CONNECT {", "og.v1."} {
		if strings.Contains(wire, s) {
			t.Errorf("%q crossed the network in the clear", s)
		}
	}
}

func TestTheBusRefusesPlaintextAndIsRefusedUnderAnotherCA(t *testing.T) {
	t.Parallel()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	if !strings.HasPrefix(srv.LocalURL(), "tls://") {
		t.Errorf("the bus advertises %s, want tls://", srv.LocalURL())
	}
	login := identitytest.Login(t, srv.LocalURL(), srv.CACert(), ledgerOutpost, r.token)
	if nc, err := nats.Connect("nats://"+srv.Addr().String(), nats.UserInfo(ledgerOutpost, r.token), nats.Timeout(time.Second)); err == nil {
		nc.Close()
		t.Error("a plaintext client connected")
	}
	if nc, err := nats.Connect(srv.LocalURL(), busca.Trust(newBusCA(t).CertPEM()), login, nats.Timeout(5*time.Second)); err == nil {
		nc.Close()
		t.Error("a client that trusts another CA connected")
	} else if !strings.Contains(err.Error(), "unknown authority") {
		t.Errorf("under another CA: %v", err)
	}
	nc, err := nats.Connect(srv.LocalURL(), busca.Trust(srv.CACert()), login)
	if err != nil {
		t.Fatalf("with the right CA: %v", err)
	}
	nc.Close()
}

// enrollment is the token an outpost of srv is started with.
func enrollment(t *testing.T, secret string, srv *bus.Server) string {
	t.Helper()
	tok, err := busca.EnrollmentToken(secret, srv.CACert())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
