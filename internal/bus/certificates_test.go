package bus_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type certRig struct {
	ledgerRig
	srv *bus.Server
}

func newCertRig(t *testing.T) certRig {
	t.Helper()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	return certRig{r, srv}
}

func (r certRig) enroll(t *testing.T, id *identity.Identity) error {
	t.Helper()
	return id.Enroll(context.Background(), r.srv.ClientURL(), r.srv.CACert())
}

func (r certRig) identity(t *testing.T, name, secret string) *identity.Identity {
	t.Helper()
	id, err := identity.Open("", name, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.enroll(t, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (r certRig) signIn(id *identity.Identity, name string, more ...nats.Option) (*nats.Conn, error) {
	return nats.Connect(r.srv.ClientURL(), append([]nats.Option{busca.Trust(r.srv.CACert()), nats.UserInfo(name, ""),
		busca.Present(id.Certificate), nats.CustomInboxPrefix(collection.InboxPrefix(name))}, more...)...)
}

func (r certRig) newToken(t *testing.T, name, secret string) {
	t.Helper()
	if _, err := r.gw.SetEnrollmentToken(r.ctx, "", name, hashHex(secret), scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
}

func (r certRig) newOutpost(t *testing.T, name string) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
		t.Fatal(err)
	}
}

// TestAnEnrollmentTokenWorksOnce is #1250: the outpost that uses a token gets a
// certificate, and whoever comes after with the same token gets nothing.
func TestAnEnrollmentTokenWorksOnce(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	id := r.identity(t, ledgerOutpost, r.token)
	nc, err := r.signIn(id, ledgerOutpost)
	if err != nil {
		t.Fatalf("with its certificate: %v", err)
	}
	defer nc.Close()
	if _, err := nc.Request(collection.WorklistSubject(ledgerOutpost), nil, 10*time.Second); err != nil {
		t.Fatalf("the outpost's worklist: %v", err)
	}

	second, err := identity.Open("", ledgerOutpost, r.token)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.enroll(t, second); !errors.Is(err, identity.ErrRefused) || !strings.Contains(err.Error(), "already used") {
		t.Errorf("a used token: %v, want a refusal that says so", err)
	}
	if second.Certificate() != nil {
		t.Error("a used token gave a certificate")
	}
	// The outpost itself may ask again: its first answer may have been lost.
	if err := r.enroll(t, id); err != nil {
		t.Errorf("the same key with the same token: %v", err)
	}
}

// Two outposts started with one token at the same moment: one of them gets in.
func TestOneOfTwoOutpostsRacingForATokenEnrolls(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	const racers = 6
	got := make(chan error, racers)
	for range racers {
		id, err := identity.Open("", ledgerOutpost, r.token)
		if err != nil {
			t.Fatal(err)
		}
		go func() { got <- r.enroll(t, id) }()
	}
	in := 0
	for range racers {
		if err := <-got; err == nil {
			in++
		} else if !errors.Is(err, identity.ErrRefused) {
			t.Errorf("a loser failed instead of being refused: %v", err)
		}
	}
	if in != 1 {
		t.Errorf("%d enrolled with one token, want 1", in)
	}
}

// TestAnEnrollmentTokenOpensNothingElse: a token is not a way to sign in. It
// cannot ask for a worklist, and cannot listen where an outpost's replies (and
// the device passwords in them) arrive.
func TestAnEnrollmentTokenOpensNothingElse(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	refused := make(chan error, 8)
	nc, err := nats.Connect(r.srv.ClientURL(), busca.Trust(r.srv.CACert()), nats.UserInfo(ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.EnrollInboxPrefix(ledgerOutpost)),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { refused <- err }))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	for what, try := range map[string]func() error{
		"publish telemetry":        func() error { return nc.Publish(collection.TelemetrySubject(ledgerOutpost), nil) },
		"ask for the worklist":     func() error { return nc.Publish(collection.WorklistSubject(ledgerOutpost), nil) },
		"renew a certificate":      func() error { return nc.Publish(collection.RenewSubject(ledgerOutpost), nil) },
		"enroll another outpost":   func() error { return nc.Publish(collection.EnrollSubject("another"), nil) },
		"hear the outpost's inbox": func() error { _, err := nc.SubscribeSync(collection.InboxPrefix(ledgerOutpost) + ".>"); return err },
		"hear its commands":        func() error { _, err := nc.SubscribeSync(collection.RunSubject(ledgerOutpost)); return err },
	} {
		if err := errors.Join(try(), nc.Flush()); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-refused:
			if !errors.Is(err, nats.ErrPermissionViolation) {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("a token could %s", what)
		}
	}
}

// TestACertificateSignsInOnlyAsItsOwnOutpost: one outpost's certificate does
// not pass for another's, and one the bus's CA did not sign passes for nobody's.
func TestACertificateSignsInOnlyAsItsOwnOutpost(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	r.newOutpost(t, "edge-2")
	r.newToken(t, "edge-2", "secret-2")
	one, two := r.identity(t, ledgerOutpost, r.token), r.identity(t, "edge-2", "secret-2")
	if nc, err := r.signIn(one, "edge-2"); err == nil {
		nc.Close()
		t.Error("one outpost signed in as another")
	}
	if nc, err := r.signIn(two, "edge-2"); err != nil {
		t.Errorf("as itself: %v", err)
	} else {
		nc.Close()
	}
	// No certificate, only the name.
	if nc, err := nats.Connect(r.srv.ClientURL(), busca.Trust(r.srv.CACert()), nats.UserInfo("edge-2", "")); err == nil {
		nc.Close()
		t.Error("a name alone signed in")
	}
	// The outpost's own key, under a certificate of someone else's making.
	forged := *two.Certificate()
	forged.Certificate = [][]byte{forgeOver(t, newBusCA(t), two, "edge-2")}
	forged.Leaf = nil
	if nc, err := nats.Connect(r.srv.ClientURL(), busca.Trust(r.srv.CACert()), nats.UserInfo("edge-2", ""),
		presentAlways(&forged)); err == nil {
		nc.Close()
		t.Error("a certificate from another CA signed in")
	}
}

// TestAReplacedOrDeletedOutpostsCertificateIsRefused: enrolling an outpost
// again, or deleting it, ends its certificate at the next sign-in, and cuts the
// connection that is already open.
func TestAReplacedOrDeletedOutpostsCertificateIsRefused(t *testing.T) {
	// Serial: it shortens the package's check of open connections.
	defer bus.SetEndedLoginsEvery(50 * time.Millisecond)()
	r := newCertRig(t)
	for how, end := range map[string]func(name string){
		"replaced": func(name string) { r.newToken(t, name, "secret-new-"+name) },
		"deleted": func(name string) {
			all := scope.Set{All: true}
			if err := r.gw.DeleteOutpost(r.ctx, "", name, all, all, storage.Edits{Components: all, Systems: all}, storage.SecretUse{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(how, func(t *testing.T) {
			name := "edge-" + how
			r.newOutpost(t, name)
			r.newToken(t, name, "secret-"+name)
			id := r.identity(t, name, "secret-"+name)
			closed := make(chan struct{})
			nc, err := r.signIn(id, name, nats.NoReconnect(), nats.ClosedHandler(func(*nats.Conn) { close(closed) }))
			if err != nil {
				t.Fatal(err)
			}
			defer nc.Close()
			select {
			case <-closed:
				t.Fatal("a certificate that holds was cut")
			case <-time.After(400 * time.Millisecond):
			}
			end(name)
			select {
			case <-closed:
			case <-time.After(10 * time.Second):
				t.Error("its open connection was never cut")
			}
			if nc, err := r.signIn(id, name); err == nil {
				nc.Close()
				t.Error("its certificate still signs in")
			}
			if err := r.enroll(t, id); err == nil {
				t.Error("its old token still enrolls")
			}
		})
	}
}

// TestACertificateRenewsOverItsOwnKey: the renewed certificate is a new one for
// the same key, and a key that was never enrolled cannot get one this way.
func TestACertificateRenewsOverItsOwnKey(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	id := r.identity(t, ledgerOutpost, r.token)
	nc, err := r.signIn(id, ledgerOutpost)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	before := id.Certificate().Leaf
	if err := id.Renew(context.Background(), nc); err != nil {
		t.Fatal(err)
	}
	after := id.Certificate().Leaf
	if before.SerialNumber.Cmp(after.SerialNumber) == 0 || busca.KeyHash(before) != busca.KeyHash(after) {
		t.Error("the renewal is not a new certificate over the same key")
	}
	again, err := r.signIn(id, ledgerOutpost)
	if err != nil {
		t.Fatalf("with the renewed certificate: %v", err)
	}
	again.Close()

	stranger, err := identity.Open("", ledgerOutpost, "another")
	if err != nil {
		t.Fatal(err)
	}
	if err := stranger.Renew(context.Background(), nc); !errors.Is(err, identity.ErrRefused) {
		t.Errorf("a new key asked to renew: %v, want a refusal", err)
	}
}

// TestAnOldTokensConnectionCannotUseTheNewToken: a connection made with a leaked
// token outlives the token. The new token's hash, which the claim may send over
// plain HTTP, gets it no certificate.
func TestAnOldTokensConnectionCannotUseTheNewToken(t *testing.T) {
	t.Parallel()
	r := newCertRig(t)
	nc, err := nats.Connect(r.srv.ClientURL(), busca.Trust(r.srv.CACert()), nats.UserInfo(ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.EnrollInboxPrefix(ledgerOutpost)))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	r.newToken(t, ledgerOutpost, "the-new-secret")
	overheard := hashHex("the-new-secret")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"request": csr, "secret": overheard, "token_hash": overheard})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := nc.Request(collection.EnrollSubject(ledgerOutpost), body, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var reply collection.CertificateReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Certificate != "" || reply.Refused == "" {
		t.Errorf("an overheard hash got a certificate: %+v", reply)
	}
	r.identity(t, ledgerOutpost, "the-new-secret") // the outpost's own is still good
}

// TestAConnectionStillSigningInIsNotCut: on a slow link the check of open
// connections can fall between the handshake and the sign-in.
func TestAConnectionStillSigningInIsNotCut(t *testing.T) {
	// Serial: it shortens the package's check of open connections.
	defer bus.SetEndedLoginsEvery(20 * time.Millisecond)()
	r := newCertRig(t)
	id := r.identity(t, ledgerOutpost, r.token)
	u, err := url.Parse(r.srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	var o nats.Options
	if err := busca.Trust(r.srv.CACert())(&o); err != nil {
		t.Fatal(err)
	}
	if err := busca.Present(id.Certificate)(&o); err != nil {
		t.Fatal(err)
	}
	c, err := tls.Dial("tcp", u.Host, o.TLSConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := bufio.NewReader(c).ReadString('\n'); err != nil { // INFO
		t.Fatal(err)
	}
	if err := c.SetReadDeadline(time.Now().Add(400 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 512)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("before it signed in: %v, want it left alone", err)
	}
}
