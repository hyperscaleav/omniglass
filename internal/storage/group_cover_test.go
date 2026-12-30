package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// coversAny is the cover of a caller that holds every right, for tests about
// something other than the cover.
func coversAny([]string) bool { return true }

// The grants a member or a provider group mapping is checked by are the ones the
// write lands on: a grant to the group that is still landing is waited for, then
// counted, and a refusal writes nothing.
func TestAGroupIsCheckedByTheGrantsItHasWhenTheWriteLands(t *testing.T) {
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
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	probe, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = probe.Close(ctx) })
	all := scope.Set{All: true}
	if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "erin"}, all); err != nil {
		t.Fatalf("create person: %v", err)
	}
	coversNoGrant := func(roleIDs []string) bool { return len(roleIDs) == 0 }

	for _, tc := range []struct {
		group, rows string
		write       func(group string) error
	}{
		{"day-shift", "user_group_member", func(group string) error {
			return gw.AddGroupMember(ctx, "", group, "erin", all, coversNoGrant)
		}},
		{"night-shift", "user_group_idp_mapping", func(group string) error {
			_, err := gw.CreateGroupIdPMapping(ctx, "", group, "https://login.example", "av-support", all, coversNoGrant)
			return err
		}},
	} {
		g, err := gw.CreateGroup(ctx, "", storage.GroupSpec{Name: tc.group}, all)
		if err != nil {
			t.Fatalf("create group: %v", err)
		}
		// A grant to the group, held open: the row lock and the insert a group
		// grant makes.
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := tx.Exec(ctx, `select 1 from user_group where id = $1 for update`, g.ID); err != nil {
			t.Fatalf("lock group: %v", err)
		}
		if _, err := tx.Exec(ctx, `insert into user_grant (group_id, role_id, scope_kind) values ($1, (select id from role where name = 'viewer'), 'all')`, g.ID); err != nil {
			t.Fatalf("grant: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- tc.write(tc.group) }()
		deadline := time.Now().Add(20 * time.Second)
		for waiting := 0; waiting == 0; {
			if err := probe.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
				t.Fatalf("read waits: %v", err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the write did not wait for the grant", tc.rows)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit grant: %v", err)
		}
		if err := <-done; !errors.Is(err, storage.ErrGroupGrantsExceed) {
			t.Errorf("%s: the write checked against the grant = %v, want ErrGroupGrantsExceed", tc.rows, err)
		}
		var n int
		if err := probe.QueryRow(ctx, `select count(*) from `+tc.rows+` where group_id = $1`, g.ID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tc.rows, err)
		}
		if n != 0 {
			t.Errorf("a refused write left %d rows in %s", n, tc.rows)
		}
	}
}
