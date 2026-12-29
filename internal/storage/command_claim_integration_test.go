package storage_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// Two pulls for one outpost at once (a retry landing on a second replica,
// #3266) deliver each due command exactly once between them: the claim is
// atomic, not a read then a mark.
func TestConcurrentCommandPullsDeliverEachCommandOnce(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switcher-c"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-c"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "line-proto", Label: "Line Proto", Version: "1.0.0", Spec: []byte(lineProtoSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpost := "switcher-c", "line-proto", "edge-c"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost, Inputs: map[string]string{"host": "10.20.4.51"},
	}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)

	const rounds, perRound = 8, 25
	for round := range rounds {
		want := map[int64]bool{}
		for range perRound {
			c, err := gw.IssueCommand(ctx, actor, "component", "switcher-c", "set-input", "", json.RawMessage(`"hdmi-2"`), nil)
			if err != nil {
				t.Fatalf("issue: %v", err)
			}
			want[c.ID] = true
		}
		seen := map[int64]int{}
		var mu sync.Mutex
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				got, err := gw.PendingOutpostCommands(ctx, "edge-c")
				if err != nil {
					t.Errorf("pull: %v", err)
					return
				}
				mu.Lock()
				for _, d := range got {
					seen[d.ID]++
				}
				mu.Unlock()
			}()
		}
		close(start)
		wg.Wait()
		for id := range want {
			if seen[id] != 1 {
				t.Fatalf("round %d: command %d delivered %d times, want exactly once", round, id, seen[id])
			}
		}
	}
}
