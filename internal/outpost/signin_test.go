package outpost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// signInFor is how edge-1 of f signs in, with its folder in dir.
func signInFor(t *testing.T, f spoolFixture, secret, dir string) SignInConfig {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"nats_url": f.srv.ClientURL(), "username": "edge-1", "ca_certificate": string(f.srv.CACert())})
	}))
	t.Cleanup(api.Close)
	token, err := busca.EnrollmentToken(secret, f.srv.CACert())
	if err != nil {
		t.Fatal(err)
	}
	return SignInConfig{ServerURL: api.URL, Name: "edge-1", Token: token, IdentityDir: dir}
}

// The outpost keeps to the name it was started with: a claim reply for another
// name is refused, and nothing is kept.
func TestAnOutpostKeepsTheNameItWasStartedWith(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", t.TempDir())
	cfg.Name = "edge-2" // signInFor's server answers for edge-1
	_, err := SignIn(f.ctx, cfg)
	if !errors.Is(err, ErrClaimRejected) || !strings.Contains(err.Error(), "the server answered for another outpost") {
		t.Errorf("err = %v, want a refusal that says the server answered for another outpost", err)
	}
	if left, err := os.ReadDir(cfg.IdentityDir); err != nil || len(left) != 0 {
		t.Errorf("the folder holds %d files (%v), want none", len(left), err)
	}
}

// pullsWork proves creds sign in as the outpost: they read its worklist.
func pullsWork(t *testing.T, creds Credentials) {
	t.Helper()
	nc, err := connectBus(creds, "edge-1")
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	defer nc.Close()
	if _, err := nc.Request(collection.WorklistSubject("edge-1"), nil, 10*time.Second); err != nil {
		t.Fatalf("the worklist: %v", err)
	}
}

// TestAnOutpostRestartsWithTheCertificateItKept: its token is used up, and it
// comes back all the same, with the token still in its settings or without it.
// Without its folder the token gets it nowhere, and it says what to do.
func TestAnOutpostRestartsWithTheCertificateItKept(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", filepath.Join(t.TempDir(), "identity"))
	first, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	pullsWork(t, first)
	again, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatalf("a restart: %v", err)
	}
	pullsWork(t, again)
	if busca.KeyHash(first.Identity.Certificate().Leaf) != busca.KeyHash(again.Identity.Certificate().Leaf) {
		t.Error("the restart signed in with another key")
	}
	noToken := cfg
	noToken.Token, noToken.ServerURL = "", "http://127.0.0.1:1"
	kept, err := SignIn(f.ctx, noToken)
	if err != nil {
		t.Fatalf("a restart without the token: %v", err)
	}
	pullsWork(t, kept)

	lost := cfg
	lost.IdentityDir = t.TempDir()
	if _, err := SignIn(f.ctx, lost); !errors.Is(err, ErrClaimRejected) || !strings.Contains(err.Error(), "already used") || !strings.Contains(err.Error(), "enroll it again") {
		t.Errorf("without its folder: %v, want a refusal that says what to do", err)
	}
}

// TestANewTokenReplacesTheOldIdentity: an outpost enrolled again and started
// with its new token over its old folder signs in, and keeps one identity.
func TestANewTokenReplacesTheOldIdentity(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	dir := t.TempDir()
	if _, err := SignIn(f.ctx, signInFor(t, f, "token-1", dir)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("token-2"))
	if _, err := f.gw.SetEnrollmentToken(f.ctx, "", "edge-1", hex.EncodeToString(sum[:]), scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	creds, err := SignIn(f.ctx, signInFor(t, f, "token-2", dir))
	if err != nil {
		t.Fatal(err)
	}
	pullsWork(t, creds)
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 1 {
		t.Errorf("the folder holds %d identities (%v), want 1", len(left), err)
	}
}

// A folder that cannot be written stops the outpost before it uses its token.
func TestAnOutpostThatCannotKeepItsKeyLeavesItsTokenUnused(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	inTheWay := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(inTheWay, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SignIn(f.ctx, signInFor(t, f, "token-1", inTheWay)); err == nil || !strings.Contains(err.Error(), "identity folder") {
		t.Fatalf("err = %v, want one that names the identity folder", err)
	}
	if _, err := SignIn(f.ctx, signInFor(t, f, "token-1", t.TempDir())); err != nil {
		t.Errorf("the token was used all the same: %v", err)
	}
}

// TestARunningOutpostSaysWhenItWasReplaced: an outpost that is enrolled again
// while it runs is refused when it reconnects. It says what to do, once, and
// keeps trying.
func TestARunningOutpostSaysWhenItWasReplaced(t *testing.T) {
	// Serial: it swaps the process's default logger and shortens the reconnect wait.
	f := newSpoolFixture(t)
	wait := reconnectWait
	reconnectWait = 20 * time.Millisecond
	defer func() { reconnectWait = wait }()
	log, prior := &syncBuffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	defer slog.SetDefault(prior)

	creds, err := SignIn(f.ctx, signInFor(t, f, "token-1", t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	relay := newBusRelay(t, f.srv.ClientURL())
	creds.NatsURL = relay.url()
	printed := make(chan string, 1)
	real, r, w := os.Stderr, (*os.File)(nil), (*os.File)(nil)
	if r, w, err = os.Pipe(); err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	go func() { b, _ := io.ReadAll(r); printed <- string(b) }()
	defer func() { os.Stderr = real }()
	nc, err := connectBus(creds, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	sum := sha256.Sum256([]byte("token-2"))
	if _, err := f.gw.SetEnrollmentToken(f.ctx, "", "edge-1", hex.EncodeToString(sum[:]), scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	relay.setDown(true)
	relay.setDown(false)

	const advice = "start it with the new token"
	for end := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), advice); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the outpost never said why it cannot connect: %s", log.String())
		}
	}
	time.Sleep(time.Second) // several more attempts
	if n := strings.Count(log.String(), advice); n != 1 {
		t.Errorf("said %d times, want once", n)
	}
	if nc.IsConnected() || nc.IsClosed() {
		t.Errorf("connected %t, closed %t: want neither, it keeps trying", nc.IsConnected(), nc.IsClosed())
	}
	// A server that cannot reach its database refuses too, so it says so first.
	for _, part := range []string{"the outpost keeps trying", "may only be unable to check it right now", "while the server is healthy"} {
		if !strings.Contains(log.String(), part) {
			t.Errorf("the advice does not say %q: %s", part, log.String())
		}
	}
	os.Stderr = real
	_ = w.Close()
	if out := <-printed; strings.Contains(out, "authorization violation") {
		t.Errorf("the library printed its own errors: %.200s", out)
	}
	// At start a refusal ends the run, so it does not say it keeps trying.
	_, err = connectBus(creds, "edge-1")
	if err == nil {
		t.Fatal("started again with the old certificate")
	}
	got := creds.Refused(err).Error()
	for _, part := range []string{advice, "may only be unable to check it right now", "while the server is healthy"} {
		if !strings.Contains(got, part) {
			t.Errorf("started again: %q, want %q", got, part)
		}
	}
	if strings.Contains(got, "keeps trying") {
		t.Errorf("started again: %q says it keeps trying", got)
	}
}

// aged gives the identity kept in dir a certificate signed that long ago.
func aged(t *testing.T, f spoolFixture, dir string, ago time.Duration) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v (%v), want one", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{}
	if err := json.Unmarshal(b, &kept); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(kept["key"]))
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	req, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := f.ca.SignOutpost(req, "edge-1", time.Now().Add(-ago))
	if err != nil {
		t.Fatal(err)
	}
	kept["certificate"] = string(cert)
	if b, err = json.Marshal(kept); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
}

const day = 24 * time.Hour

// TestARunningOutpostRenewsItsCertificate: one in its last month is replaced
// over the outpost's own connection, and the new one is kept for a restart.
func TestARunningOutpostRenewsItsCertificate(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", t.TempDir())
	if _, err := SignIn(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	aged(t, f, cfg.IdentityDir, 65*day)
	creds, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(creds.Identity.Certificate().Leaf.NotAfter); left > 30*day {
		t.Fatalf("the certificate has %s left, want an old one", left)
	}
	nc, err := connectBus(creds, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	go KeepRenewed(ctx, creds.Identity, nc, slog.Default())
	for end := time.Now().Add(20 * time.Second); time.Until(creds.Identity.Certificate().Leaf.NotAfter) < 80*day; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the certificate was never renewed")
		}
	}
	stop()
	again, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(again.Identity.Certificate().Leaf.NotAfter) < 80*day {
		t.Error("a restart went back to the old certificate")
	}
	pullsWork(t, again)
}

// TestARenewalThatCouldNotBeSavedIsSavedLater: a renewal the folder would not
// take (a full disk, a folder that is gone) is held, and saved once it can be,
// so a restart does not go back to the old certificate.
func TestARenewalThatCouldNotBeSavedIsSavedLater(t *testing.T) {
	// Serial: it shortens the retry wait.
	wait := saveRetryEvery
	saveRetryEvery = 20 * time.Millisecond
	defer func() { saveRetryEvery = wait }()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", t.TempDir())
	if _, err := SignIn(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	aged(t, f, cfg.IdentityDir, 65*day)
	creds, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := connectBus(creds, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	// Moved away rather than made read-only, which would not stop root.
	away := cfg.IdentityDir + "-away"
	if err := os.Rename(cfg.IdentityDir, away); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	log := &syncBuffer{}
	go KeepRenewed(ctx, creds.Identity, nc, slog.New(slog.NewTextHandler(log, nil)))
	const unsaved = "could not save it"
	for end := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), unsaved); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the renewal that could not be saved was never said: %s", log.String())
		}
	}
	if time.Until(creds.Identity.Certificate().Leaf.NotAfter) < 80*day {
		t.Fatal("the renewed certificate is not held")
	}
	if err := os.Rename(away, cfg.IdentityDir); err != nil {
		t.Fatal(err)
	}
	noToken := cfg
	noToken.Token, noToken.ServerURL = "", "http://127.0.0.1:1"
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		again, err := SignIn(f.ctx, noToken)
		if err == nil && time.Until(again.Identity.Certificate().Leaf.NotAfter) > 80*day {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the renewed certificate was never saved (%v)", err)
		}
	}
	if n := strings.Count(log.String(), unsaved); n != 1 {
		t.Errorf("the failed save was said %d times, want once: %s", n, log.String())
	}
}

// TestAnOutpostAwayPastItsCertificatesEnd: with its token still in its settings
// it gets a new certificate over its own key. Without the token it says to
// enroll it again.
func TestAnOutpostAwayPastItsCertificatesEnd(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", t.TempDir())
	if _, err := SignIn(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	aged(t, f, cfg.IdentityDir, 100*day)
	noToken := cfg
	noToken.Token = ""
	if _, err := SignIn(f.ctx, noToken); !errors.Is(err, ErrClaimRejected) || !strings.Contains(err.Error(), "enroll the outpost again") {
		t.Errorf("without its token: %v, want a refusal that says what to do", err)
	}
	creds, err := SignIn(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	pullsWork(t, creds)
}

// TestARunningOutpostCutOffPastItsCertificatesEnd: an outage can outlast the
// certificate. The outpost trades its token again, for the same key, and is back
// without a restart.
func TestARunningOutpostCutOffPastItsCertificatesEnd(t *testing.T) {
	t.Parallel()
	f := newSpoolFixture(t)
	cfg := signInFor(t, f, "token-1", t.TempDir())
	if _, err := SignIn(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	aged(t, f, cfg.IdentityDir, 100*day)
	id, err := identity.Open(cfg.IdentityDir, "edge-1", "token-1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	go KeepRenewed(ctx, id, nil, slog.Default())
	for end := time.Now().Add(20 * time.Second); !id.Usable(time.Now()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the outpost never got another certificate")
		}
	}
	pullsWork(t, Credentials{NatsURL: f.srv.ClientURL(), Username: "edge-1", Identity: id, CACert: f.srv.CACert()})
}
