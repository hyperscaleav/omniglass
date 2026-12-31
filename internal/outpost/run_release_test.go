package outpost_test

import (
	"context"
	"errors"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// An outpost on the server's release gets its work and says which it runs; one
// on another is refused, told what to upgrade to, and still shows up (#3403).
func TestAnOutpostOnAnotherReleaseIsRefused(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	sameToken := enrolledOutpost(t, ctx, gw, "edge-same")
	otherToken := enrolledOutpost(t, ctx, gw, "edge-other")
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Release: "v0.2.0"}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	says := func(name, version string) func() bool {
		return func() bool {
			o, err := gw.GetOutpost(ctx, name, scope.Set{All: true})
			if err != nil {
				t.Fatalf("get outpost: %v", err)
			}
			return o.ReleaseVersion != nil && *o.ReleaseVersion == version
		}
	}

	if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-same", Token: enrollment(t, sameToken, srv), IdentityDir: identitytest.Dir(t, sameToken),
		Version: "v0.2.0", Once: true}); err != nil {
		t.Fatalf("the same release: %v", err)
	}
	pollUntil(t, 10*time.Second, "the outpost's release", says("edge-same", "v0.2.0"))

	_, err = outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-other", Token: enrollment(t, otherToken, srv), IdentityDir: identitytest.Dir(t, otherToken),
		Version: "v0.1.0", Once: true})
	if !errors.Is(err, collection.ErrWorklistRefused) || !strings.Contains(err.Error(), "update the outpost to v0.2.0") {
		t.Fatalf("another release = %v, want a refusal saying what to upgrade to", err)
	}

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-other", Token: enrollment(t, otherToken, srv), IdentityDir: identitytest.Dir(t, otherToken),
			Version: "v0.1.0", HeartbeatEvery: 100 * time.Millisecond})
		ran <- err
	}()
	defer func() { stop(); <-ran }()
	pollUntil(t, 10*time.Second, "the refused outpost's release", says("edge-other", "v0.1.0"))
}
