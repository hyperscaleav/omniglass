package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// A system goes inside another by being added to it, and comes out by being
// removed: no loop, no system inside itself, and no outer that does not exist.
func TestPuttingASystemInsideAnother(t *testing.T) {
	t.Parallel()
	gw := storagetest.NewDB(t)
	ctx := context.Background()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-a"}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-b"}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-mid", MemberOf: strptr("sys-a"), MemberOfWrite: everything}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-leaf", MemberOf: strptr("sys-mid"), MemberOfWrite: everything}, all)

	// A second outer system is another membership, and leaving the first
	// leaves the second.
	if err := gw.AddMemberSystem(ctx, "", "sys-b", "sys-mid", all, all); err != nil {
		t.Fatalf("add sys-mid to sys-b: %v", err)
	}
	if err := gw.RemoveMemberSystem(ctx, "", "sys-a", "sys-mid", all, all); err != nil {
		t.Fatalf("take sys-mid out of sys-a: %v", err)
	}
	// Loops: sys-b cannot go inside sys-leaf, which it holds, nor sys-mid
	// inside itself.
	if err := gw.AddMemberSystem(ctx, "", "sys-leaf", "sys-b", all, all); !errors.Is(err, storage.ErrSystemCycle) {
		t.Fatalf("add sys-b under what it holds err = %v, want ErrSystemCycle", err)
	}
	if err := gw.AddMemberSystem(ctx, "", "sys-mid", "sys-mid", all, all); !errors.Is(err, storage.ErrSystemCycle) {
		t.Fatalf("add sys-mid to itself err = %v, want ErrSystemCycle", err)
	}
	if err := gw.AddMemberSystem(ctx, "", "ghost", "sys-mid", all, all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("unknown outer err = %v, want ErrSystemNotFound", err)
	}
}

// Adding a system to another takes system:update on both: one the caller can
// read is forbidden, one they cannot is not found (#1964).
func TestPuttingASystemInsideAnotherTakesUpdateOnBoth(t *testing.T) {
	t.Parallel()
	gw := storagetest.NewDB(t)
	ctx := context.Background()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	inA := mustCreateSystem(t, gw, storage.SystemSpec{Name: "ss-in-a"}, all)
	move := mustCreateSystem(t, gw, storage.SystemSpec{Name: "ss-move"}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "ss-root-b"}, all)
	mine := scope.Set{IDs: []string{inA.ID, move.ID}}

	var need *storage.SystemUpdateNeeded
	if err := gw.AddMemberSystem(ctx, "", "ss-root-b", "ss-move", all, mine); !errors.As(err, &need) || need.System != "ss-root-b" {
		t.Fatalf("add to a readable system outside update err = %v, want update needed on ss-root-b", err)
	}
	if err := gw.AddMemberSystem(ctx, "", "ss-root-b", "ss-move", mine, mine); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("add to an unreadable system err = %v, want ErrSystemNotFound", err)
	}
	if err := gw.AddMemberSystem(ctx, "", "ss-in-a", "ss-move", mine, mine); err != nil {
		t.Fatalf("add with update on both: %v", err)
	}
}

// TestMoveSystemAudited is TestMoveComponentAudited's system twin: :move
// writes its own DISTINCT audit verb, "move", not the generic "update" a
// PATCH writes.
func TestMoveSystemAudited(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-audit-root"}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "sys-audit-leaf"}, all)

	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "sys-audit-hq", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("create location: %v", err)
	}
	if _, err := gw.MoveSystem(ctx, "", "sys-audit-leaf", storage.SystemMove{LocationName: strptr("sys-audit-hq")}, all, all, all); err != nil {
		t.Fatalf("move: %v", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	var verb string
	if err := conn.QueryRow(ctx,
		`select verb from audit_log where resource = 'system' and resource_id = (select id::text from system where name = 'sys-audit-leaf') order by ts desc limit 1`,
	).Scan(&verb); err != nil {
		t.Fatalf("query audit row: %v", err)
	}
	if verb != "move" {
		t.Fatalf("audit verb = %q, want move", verb)
	}
}
