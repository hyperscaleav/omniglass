package storage_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Anonymous OAuth client registration is bounded (#3235): registration is
// open (RFC 7591), so the clients nobody consented to are capped, the oldest
// removed past the cap, and expire a day after they registered. A client a
// person consented to is never removed by either. Skipped under -short.

const loopbackRedirect = "http://127.0.0.1:53682/callback"

// oauthBoundFixture is a seeded gateway with an owner, the raw pool a test
// ages rows through, and the owner's id a consent is made as.
type oauthBoundFixture struct {
	ctx   context.Context
	gw    *storage.PG
	pool  *pgxpool.Pool
	owner string
}

func newOAuthBoundFixture(t *testing.T) oauthBoundFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	root, err := gw.AuthenticateBearer(ctx, hash)
	if err != nil {
		t.Fatalf("authenticate root: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return oauthBoundFixture{ctx: ctx, gw: gw, pool: pool, owner: root.ID}
}

func (f oauthBoundFixture) register(t *testing.T, name string) string {
	t.Helper()
	c, err := f.gw.RegisterOAuthClient(f.ctx, name, []string{loopbackRedirect})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return c.ID
}

// consent is a person approving the client: the code it produces, already
// expired, so nothing but the consent itself keeps the client.
func (f oauthBoundFixture) consent(t *testing.T, clientID string) {
	t.Helper()
	hash := []byte("code-for-" + clientID)
	if err := f.gw.CreateOAuthCode(f.ctx, storage.OAuthCode{
		Hash: hash, ClientID: clientID, UserID: f.owner, RedirectURI: loopbackRedirect,
		CodeChallenge: "challenge", Resource: "http://x/mcp", Roles: []string{"viewer"},
		ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("consent: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `update oauth_code set expires_at = now() - interval '1 minute' where client_id = $1`, clientID); err != nil {
		t.Fatal(err)
	}
}

// age moves a client's registration back by d.
func (f oauthBoundFixture) age(t *testing.T, clientID string, d time.Duration) {
	t.Helper()
	if _, err := f.pool.Exec(f.ctx,
		`update oauth_client set created_at = created_at - $2::interval, fetched_at = fetched_at - $2::interval where id = $1`,
		clientID, fmt.Sprintf("%d seconds", int(d.Seconds()))); err != nil {
		t.Fatal(err)
	}
}

func (f oauthBoundFixture) exists(t *testing.T, clientID string) bool {
	t.Helper()
	_, found, err := f.gw.GetOAuthClient(f.ctx, clientID)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func (f oauthBoundFixture) clients(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, `select count(*) from oauth_client`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Past the cap, a registration removes the oldest unconsented clients, never
// a consented one however old, so the table holds at most the cap of clients
// nobody consented to.
func TestUnconsentedOAuthClientsStayUnderTheCap(t *testing.T) {
	t.Parallel()
	f := newOAuthBoundFixture(t)
	kept := f.register(t, "kept")
	f.consent(t, kept)
	f.age(t, kept, time.Hour)
	// The cap's worth of unconsented clients, each a second younger than the
	// last and all younger than the consented one.
	if _, err := f.pool.Exec(f.ctx, `
		insert into oauth_client (client_name, redirect_uris, created_at)
		select 'filler ' || i, array[$2], now() - interval '30 minutes' + i * interval '1 second'
		from generate_series(1, $1) i`, storage.OAuthUnconsentedCap, loopbackRedirect); err != nil {
		t.Fatal(err)
	}
	var oldest []string
	rows, err := f.pool.Query(f.ctx, `select id from oauth_client where client_name like 'filler %' order by created_at limit 3`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		oldest = append(oldest, id)
	}
	rows.Close()

	var fresh []string
	for i := range 3 {
		fresh = append(fresh, f.register(t, fmt.Sprintf("fresh %d", i)))
	}
	if got, want := f.clients(t), storage.OAuthUnconsentedCap+1; got != want {
		t.Errorf("clients after three registrations past the cap = %d, want %d (the cap plus the consented one)", got, want)
	}
	for _, id := range oldest {
		if f.exists(t, id) {
			t.Errorf("the oldest unconsented client %s outlived the cap", id)
		}
	}
	for _, id := range fresh {
		if !f.exists(t, id) {
			t.Errorf("a client that just registered (%s) was removed", id)
		}
	}
	if !f.exists(t, kept) {
		t.Error("the cap removed a client a person consented to")
	}
}

// Registrations racing past the cap still leave it held: each one bounds the
// table with the others' rows in view.
func TestConcurrentRegistrationsHoldTheCap(t *testing.T) {
	t.Parallel()
	f := newOAuthBoundFixture(t)
	if _, err := f.pool.Exec(f.ctx, `
		insert into oauth_client (client_name, redirect_uris)
		select 'filler ' || i, array[$2] from generate_series(1, $1) i`, storage.OAuthUnconsentedCap-2, loopbackRedirect); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if _, err := f.gw.RegisterOAuthClient(f.ctx, fmt.Sprintf("racer %d", i), []string{loopbackRedirect}); err != nil {
				t.Errorf("register racer %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if got := f.clients(t); got != storage.OAuthUnconsentedCap {
		t.Errorf("clients after racing registrations = %d, want the cap %d", got, storage.OAuthUnconsentedCap)
	}
}

// An unconsented client expires a day after it registered, swept by the next
// registration or metadata-document read; a consented one stays though its
// code is spent and it holds no token.
func TestUnconsentedOAuthClientsExpire(t *testing.T) {
	t.Parallel()
	f := newOAuthBoundFixture(t)
	stale := f.register(t, "stale")
	young := f.register(t, "young")
	consented := f.register(t, "consented")
	f.consent(t, consented)
	doc, err := f.gw.UpsertOAuthMetadataClient(f.ctx, "https://client.example/doc", "doc", []string{loopbackRedirect})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{stale, consented, doc.ID} {
		f.age(t, id, 25*time.Hour)
	}
	f.age(t, young, 23*time.Hour)

	f.register(t, "sweeper")
	if f.exists(t, stale) {
		t.Error("an unconsented client a day old outlived the next registration")
	}
	if _, found, err := f.gw.GetOAuthClientByURL(f.ctx, "https://client.example/doc"); err != nil || found {
		t.Errorf("an unconsented metadata-document client a day old outlived the next registration (found %v, %v)", found, err)
	}
	if !f.exists(t, young) {
		t.Error("an unconsented client under a day old was removed")
	}
	if !f.exists(t, consented) {
		t.Error("a client a person consented to expired with its code spent")
	}

	// A metadata-document read sweeps too.
	f.age(t, young, 2*time.Hour)
	if _, err := f.gw.UpsertOAuthMetadataClient(f.ctx, "https://other.example/doc", "other", []string{loopbackRedirect}); err != nil {
		t.Fatal(err)
	}
	if f.exists(t, young) {
		t.Error("an unconsented client a day old outlived a metadata-document read")
	}
	if !f.exists(t, consented) {
		t.Error("a metadata-document read removed a consented client")
	}
}

// The cap runs on a metadata-document read as on a registration, and never
// removes the client the call itself just stored, even when every other
// unconsented client is younger (a registration that waited behind others
// for the lock stamps its row with the time it began).
func TestTheCapKeepsTheClientJustStored(t *testing.T) {
	t.Parallel()
	f := newOAuthBoundFixture(t)
	if _, err := f.pool.Exec(f.ctx, `
		insert into oauth_client (client_name, redirect_uris, created_at)
		select 'filler ' || i, array[$2], now() + interval '1 minute' + i * interval '1 second'
		from generate_series(1, $1) i`, storage.OAuthUnconsentedCap, loopbackRedirect); err != nil {
		t.Fatal(err)
	}
	reg := f.register(t, "late registration")
	if !f.exists(t, reg) {
		t.Error("a registration's own cap removed the client it just stored")
	}
	doc, err := f.gw.UpsertOAuthMetadataClient(f.ctx, "https://client.example/late", "late doc", []string{loopbackRedirect})
	if err != nil {
		t.Fatal(err)
	}
	if !f.exists(t, doc.ID) {
		t.Error("a metadata-document read's own cap removed the client it just stored")
	}
	if got := f.clients(t); got != storage.OAuthUnconsentedCap {
		t.Errorf("clients after a registration and a document read past the cap = %d, want the cap %d", got, storage.OAuthUnconsentedCap)
	}
}

// A consent whose client the bounds removed in the meantime is told so, not
// failed: the person starts the sign-in again.
func TestConsentToARemovedClientIsNotFound(t *testing.T) {
	t.Parallel()
	f := newOAuthBoundFixture(t)
	gone := f.register(t, "gone")
	if _, err := f.pool.Exec(f.ctx, `delete from oauth_client where id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	err := f.gw.CreateOAuthCode(f.ctx, storage.OAuthCode{
		Hash: []byte("code"), ClientID: gone, UserID: f.owner, RedirectURI: loopbackRedirect,
		CodeChallenge: "challenge", Resource: "http://x/mcp", Roles: []string{"viewer"},
		ExpiresAt: time.Now().Add(time.Minute),
	})
	if !errors.Is(err, storage.ErrOAuthClientGone) {
		t.Fatalf("a code for a removed client = %v, want ErrOAuthClientGone", err)
	}
}
