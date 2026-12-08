package outpost_test

import (
	"context"
	"errors"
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

// An outpost on an older release keeps working and says which it is; one that
// speaks a protocol the server does not is refused, told why, and still shows
// up with its version (#3403).
func TestAnOutpostsVersionAndProtocol(t *testing.T) {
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
	oldToken := enrolledOutpost(t, ctx, gw, "edge-old")
	newToken := enrolledOutpost(t, ctx, gw, "edge-new")
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL())))
	defer apiSrv.Close()

	says := func(name, version string, protocol int) func() bool {
		return func() bool {
			o, err := gw.GetOutpost(ctx, name, scope.Set{All: true})
			if err != nil {
				t.Fatalf("get outpost: %v", err)
			}
			return o.ReleaseVersion != nil && *o.ReleaseVersion == version &&
				o.ProtocolVersion != nil && *o.ProtocolVersion == protocol
		}
	}

	if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-old", Token: oldToken,
		Version: "v0.0.1", Once: true}); err != nil {
		t.Fatalf("an older release on the same protocol: %v", err)
	}
	pollUntil(t, 10*time.Second, "the older outpost's version", says("edge-old", "v0.0.1", collection.ProtocolVersion))

	_, err = outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-new", Token: newToken,
		Version: "v9.0.0", Protocol: 99, Once: true})
	if !errors.Is(err, collection.ErrWorklistRefused) || !strings.Contains(err.Error(), "99") {
		t.Fatalf("protocol 99 = %v, want a refusal naming it", err)
	}

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-new", Token: newToken,
			Version: "v9.0.0", Protocol: 99, HeartbeatEvery: 100 * time.Millisecond})
		ran <- err
	}()
	defer func() { stop(); <-ran }()
	pollUntil(t, 10*time.Second, "the refused outpost's version", says("edge-new", "v9.0.0", 99))
}
