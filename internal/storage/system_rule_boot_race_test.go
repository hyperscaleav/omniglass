package storage_test

import (
	"context"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Two servers starting together on a database without the shipped system
// rules, which is every install's first start after the upgrade, both start:
// one writes the rules and the other finds them. Each read "no such rule" and
// wrote it, so the second failed on the name and its server did not start
// (#3697).
func TestTwoServersStartingTogetherBothWriteTheShippedRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	var servers []*storage.PG
	for range 2 {
		gw, err := storage.NewPG(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		servers = append(servers, gw)
	}
	if err := seed.Run(ctx, servers[0]); err != nil {
		t.Fatal(err)
	}
	f := &sysAlarmFixture{gw: servers[0], dsn: dsn, ctx: ctx}
	for range 10 {
		f.exec(t, `delete from system_event_rule where namespace = 'builtin'`)
		start := make(chan struct{})
		errs := make([]error, len(servers))
		var wg sync.WaitGroup
		for i, gw := range servers {
			wg.Go(func() {
				<-start
				errs[i] = seed.Run(ctx, gw)
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("server %d did not start: %v", i+1, err)
			}
		}
		if got := f.rows(t, `select count(*) || ' rules, ' || (select count(*) from system_event_rule_binding where official and platform) || ' bindings' from system_event_rule where namespace = 'builtin'`)[0]; got != "3 rules, 3 bindings" {
			t.Fatalf("after two servers started, the database holds %s, want 3 rules, 3 bindings", got)
		}
	}
}
