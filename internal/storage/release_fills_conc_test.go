package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// A filler's delete ends its fills (#3755). An unassign of the same fill can
// commit while the delete waits on the slot's position lock; the delete then
// finds the fill already gone, and must treat it as ended, not fail. This drives
// the unassign by hand, holding it open after its fill delete until the
// component's delete is blocked on the lock, so the window is entered every run.
func TestFillerDeleteSurvivesAnUnassignThatEndedItsFill(t *testing.T) {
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
	all := scope.Set{All: true}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "fill-room"}, all, all, all); err != nil {
		t.Fatalf("system: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "fill-room", storage.SystemSlotSpec{Name: "mic", Label: "Mic", Quorum: new(1)}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	product := storagetest.MintProduct(t, ctx, gw, "").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "fill-dsp", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := gw.AssignSlot(ctx, "", "fill-room", "mic", "fill-dsp", all, all, all, all); err != nil {
		t.Fatalf("assign: %v", err)
	}

	open := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	unassign, watcher := open(), open()

	var systemID, slotID string
	if err := unassign.QueryRow(ctx, `select s.id::text, sl.id::text from system s join system_slot sl on sl.name = 'mic'
		where s.name = 'fill-room'`).Scan(&systemID, &slotID); err != nil {
		t.Fatalf("ids: %v", err)
	}

	// The unassign, as UnassignSlot issues it: the position lock, then the fill's
	// delete, held open.
	tx, err := unassign.Begin(ctx)
	if err != nil {
		t.Fatalf("begin unassign: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSlotPositionLockKey(systemID, slotID)); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if tag, err := tx.Exec(ctx, `delete from slot_fill where system_id = $1::uuid and slot_id = $2::uuid`, systemID, slotID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("unassign delete: %v (%d rows)", err, tag.RowsAffected())
	}

	done := make(chan error, 1)
	go func() {
		done <- gw.DeleteComponent(ctx, "", "fill-dsp", all, all, storage.Edits{Components: all, Systems: all})
	}()

	blocked := false
	for range 400 {
		var n int
		if err := watcher.QueryRow(ctx, `
			select count(*) from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock' and state = 'active' and pid <> pg_backend_pid()`).Scan(&n); err != nil {
			t.Fatalf("watch: %v", err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("the delete never blocked on the slot, so the race window was never entered and this test proves nothing")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit unassign: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the component's delete failed because an unassign ended its fill first: %v", err)
	}
}

// A component's delete ends its fills (#3755), so a fill that lands while the
// delete runs must either wait for it or be seen by it. This drives the
// assign by hand, holding open its membership and fill inserts until the
// delete is blocked, then commits them: the delete must end that fill too,
// not fail on the fill its cascade orphans.
func TestComponentDeleteSeesAFillThatLandsWhileItRuns(t *testing.T) {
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
	all := scope.Set{All: true}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "race-room"}, all, all, all); err != nil {
		t.Fatalf("system: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "race-room", storage.SystemSlotSpec{Name: "mic", Label: "Mic", Quorum: new(1)}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	product := storagetest.MintProduct(t, ctx, gw, "").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "race-dsp", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}

	open := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	assign, watcher := open(), open()

	var systemID, slotID, componentID string
	if err := assign.QueryRow(ctx, `select s.id::text, sl.id::text, c.id::text from system s
		join system_slot sl on sl.name = 'mic' join component c on c.name = 'race-dsp'
		where s.name = 'race-room'`).Scan(&systemID, &slotID, &componentID); err != nil {
		t.Fatalf("ids: %v", err)
	}

	// The assign, as AssignSlot issues it: the membership, then the fill on
	// it, held open.
	tx, err := assign.Begin(ctx)
	if err != nil {
		t.Fatalf("begin assign: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var membershipID string
	if err := tx.QueryRow(ctx, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
		values ($1::uuid, $2::uuid, 'hand') returning id::text`, systemID, componentID).Scan(&membershipID); err != nil {
		t.Fatalf("assign membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		values ($1::uuid, $2::uuid, $3::uuid, 1)`, systemID, slotID, membershipID); err != nil {
		t.Fatalf("assign fill: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- gw.DeleteComponent(ctx, "", "race-dsp", all, all, storage.Edits{Components: all, Systems: all})
	}()

	blocked := false
	for range 400 {
		var n int
		if err := watcher.QueryRow(ctx, `
			select count(*) from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock' and state = 'active' and pid <> pg_backend_pid()`).Scan(&n); err != nil {
			t.Fatalf("watch: %v", err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("the delete never blocked on the assign, so the race window was never entered and this test proves nothing")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit assign: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the component's delete failed on a fill that landed while it ran: %v", err)
	}
	var left int
	if err := watcher.QueryRow(ctx, `select count(*) from slot_fill`).Scan(&left); err != nil {
		t.Fatalf("count fills: %v", err)
	}
	if left != 0 {
		t.Errorf("fills left on race-room = %d, want the deleted component's fill ended", left)
	}
}

// The same race when the component is already a member of the system: the
// assign then reuses the membership and inserts only the fill, so nothing
// key-locks the component row. The assign holds the member-write locks from its
// membership write to commit. The delete waits on them, then reads the fills
// again, so it ends that fill too.
func TestComponentDeleteSeesAFillMadeOnAnExistingMembership(t *testing.T) {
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
	all := scope.Set{All: true}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "member-room"}, all, all, all); err != nil {
		t.Fatalf("system: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "member-room", storage.SystemSlotSpec{Name: "mic", Label: "Mic", Quorum: new(1)}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	product := storagetest.MintProduct(t, ctx, gw, "").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "member-dsp", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := gw.AddMember(ctx, "", "member-room", "member-dsp", all, all, all, all); err != nil {
		t.Fatalf("add member: %v", err)
	}

	open := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	assign, watcher := open(), open()

	var systemID, slotID, componentID, membershipID string
	if err := assign.QueryRow(ctx, `select s.id::text, sl.id::text, c.id::text, m.id::text from system s
		join system_slot sl on sl.name = 'mic' join component c on c.name = 'member-dsp'
		join membership_relationship m on m.downstream_system_id = s.id and m.upstream_component_id = c.id
		where s.name = 'member-room'`).Scan(&systemID, &slotID, &componentID, &membershipID); err != nil {
		t.Fatalf("ids: %v", err)
	}

	// The assign, as AssignSlot issues it on an existing membership: the
	// member-write locks, then only the fill, held open.
	tx, err := assign.Begin(ctx)
	if err != nil {
		t.Fatalf("begin assign: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := storage.ExportLockMemberWrite(ctx, tx, componentID); err != nil {
		t.Fatalf("member lock: %v", err)
	}
	if _, err := tx.Exec(ctx, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		values ($1::uuid, $2::uuid, $3::uuid, 1)`, systemID, slotID, membershipID); err != nil {
		t.Fatalf("assign fill: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- gw.DeleteComponent(ctx, "", "member-dsp", all, all, storage.Edits{Components: all, Systems: all})
	}()

	blocked := false
	for range 400 {
		var n int
		if err := watcher.QueryRow(ctx, `
			select count(*) from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock' and state = 'active' and pid <> pg_backend_pid()`).Scan(&n); err != nil {
			t.Fatalf("watch: %v", err)
		}
		if n > 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("the delete never blocked on the assign, so the race window was never entered and this test proves nothing")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit assign: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the component's delete failed on a fill made on an existing membership: %v", err)
	}
	var left int
	if err := watcher.QueryRow(ctx, `select count(*) from slot_fill where system_id = $1::uuid`, systemID).Scan(&left); err != nil {
		t.Fatalf("count fills: %v", err)
	}
	if left != 0 {
		t.Errorf("fills left on member-room = %d, want the deleted component's fill ended", left)
	}
}

// An assign takes the slot's position lock, then the member-write locks. A
// delete of the component filling that slot must take them in the same order:
// the position lock first. If it took the member-write locks first, it would
// wait on the position lock while the assign waits on the member-write locks,
// and the two would deadlock. The assign here is played by hand: it holds the
// position lock, the delete starts, and only then does the assign ask for the
// member-write locks. It looks for the cycle first, so it is the side Postgres
// ends.
func TestComponentDeleteTakesSlotLocksBeforeMemberLocks(t *testing.T) {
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
	all := scope.Set{All: true}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "order-room"}, all, all, all); err != nil {
		t.Fatalf("system: %v", err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "order-room", storage.SystemSlotSpec{Name: "mic", Label: "Mic", Quorum: new(1)}); err != nil {
		t.Fatalf("declare slot: %v", err)
	}
	product := storagetest.MintProduct(t, ctx, gw, "").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "order-dsp", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := gw.AssignSlot(ctx, "", "order-room", "mic", "order-dsp", all, all, all, all); err != nil {
		t.Fatalf("assign: %v", err)
	}

	open := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	assign := open()
	var systemID, slotID, componentID string
	if err := assign.QueryRow(ctx, `select s.id::text, sl.id::text, c.id::text from system s
		join system_slot sl on sl.system_id = s.id and sl.name = 'mic' join component c on c.name = 'order-dsp'
		where s.name = 'order-room'`).Scan(&systemID, &slotID, &componentID); err != nil {
		t.Fatalf("ids: %v", err)
	}

	tx, err := assign.Begin(ctx)
	if err != nil {
		t.Fatalf("begin assign: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local deadlock_timeout = '20ms'`); err != nil {
		t.Fatalf("deadlock timeout: %v", err)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('slot_fill/' || $1 || '/' || $2, 0))`, systemID, slotID); err != nil {
		t.Fatalf("position lock: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- gw.DeleteComponent(ctx, "", "order-dsp", all, all, storage.Edits{Components: all, Systems: all})
	}()
	waitForWaiters(t, ctx, tx, 1, nil)

	merr := storage.ExportLockMemberWrite(ctx, tx, componentID)
	if merr == nil {
		merr = tx.Commit(ctx)
	}
	derr := <-done
	if isDeadlock(merr) || isDeadlock(derr) {
		t.Fatalf("an assign and the delete of its component deadlocked: assign %v, delete %v", merr, derr)
	}
	if merr != nil || derr != nil {
		t.Fatalf("assign %v, delete %v", merr, derr)
	}
}

// The system version: a child system filling a slot on its parent. The delete
// of the child must take the slot's position lock before the label lock, as an
// assign does. The assign is played by hand, as in the component test.
func TestSystemDeleteTakesSlotLocksBeforeTheLabelLock(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newSysAlarmFixture(t)
	ctx := f.ctx
	f.childRoom(t)

	assign, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = assign.Close(ctx) })
	var systemID, slotID string
	if err := assign.QueryRow(ctx, `select s.id::text, sl.id::text from system s
		join system_slot sl on sl.system_id = s.id and sl.name = 'codecs' where s.name = 'room-101'`).Scan(&systemID, &slotID); err != nil {
		t.Fatalf("ids: %v", err)
	}
	tx, err := assign.Begin(ctx)
	if err != nil {
		t.Fatalf("begin assign: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local deadlock_timeout = '20ms'`); err != nil {
		t.Fatalf("deadlock timeout: %v", err)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSlotPositionLockKey(systemID, slotID)); err != nil {
		t.Fatalf("position lock: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- f.gw.DeleteSystem(ctx, "", "codec-a", f.all, f.all) }()
	waitForWaiters(t, ctx, tx, 1, nil)

	lerr := storage.ExportLockLabelRecompute(ctx, tx)
	if lerr == nil {
		lerr = tx.Commit(ctx)
	}
	derr := <-done
	if isDeadlock(lerr) || isDeadlock(derr) {
		t.Fatalf("an assign and the delete of its child system deadlocked: assign %v, delete %v", lerr, derr)
	}
	if lerr != nil || derr != nil {
		t.Fatalf("assign %v, delete %v", lerr, derr)
	}
}

// A fill can land on a slot the delete did not lock at its start. The delete
// sees it only once it holds the label lock, and an assign may hold that slot's
// position lock then. It must not wait for the slot under the label lock: it
// starts over, and finishes once that assign commits. Three connections: the
// delete, one that makes the new fill while the delete waits for the label
// lock, and one that holds the new slot's position lock.
func TestComponentDeleteDoesNotWaitForANewSlotUnderTheLabelLock(t *testing.T) {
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
	all := scope.Set{All: true}

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "busy-room"}, all, all, all); err != nil {
		t.Fatalf("system: %v", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "busy-room-b"}, all, all, all); err != nil {
		t.Fatalf("second system: %v", err)
	}
	// A membership carries one fill, so the new fill lands on the component's
	// membership of a second system.
	for _, x := range [][2]string{{"busy-room", "first"}, {"busy-room-b", "second"}} {
		if _, err := gw.SetSystemSlot(ctx, "", "system", x[0], storage.SystemSlotSpec{Name: x[1], Label: x[1], Quorum: new(1)}); err != nil {
			t.Fatalf("declare slot: %v", err)
		}
	}
	product := storagetest.MintProduct(t, ctx, gw, "").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "busy-dsp", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := gw.AssignSlot(ctx, "", "busy-room", "first", "busy-dsp", all, all, all, all); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if err := gw.AddMember(ctx, "", "busy-room-b", "busy-dsp", all, all, all, all); err != nil {
		t.Fatalf("add member: %v", err)
	}

	open := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	maker, holder := open(), open()
	var systemID, secondID, componentID, membershipID string
	if err := maker.QueryRow(ctx, `select s.id::text, sl.id::text, c.id::text, m.id::text from system s
		join system_slot sl on sl.system_id = s.id and sl.name = 'second' join component c on c.name = 'busy-dsp'
		join membership_relationship m on m.downstream_system_id = s.id and m.upstream_component_id = c.id
		where s.name = 'busy-room-b'`).Scan(&systemID, &secondID, &componentID, &membershipID); err != nil {
		t.Fatalf("ids: %v", err)
	}

	// The fill's maker holds the label and member locks, so the delete reads
	// its fills (one slot), locks that slot, and waits for the label lock.
	mk, err := maker.Begin(ctx)
	if err != nil {
		t.Fatalf("begin maker: %v", err)
	}
	defer func() { _ = mk.Rollback(ctx) }()
	if err := storage.ExportLockMemberWrite(ctx, mk, componentID); err != nil {
		t.Fatalf("member lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- gw.DeleteComponent(ctx, "", "busy-dsp", all, all, storage.Edits{Components: all, Systems: all})
	}()
	waitForWaiters(t, ctx, mk, 1, nil)

	// Meanwhile the new fill lands, and another assign holds its slot.
	if _, err := mk.Exec(ctx, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		values ($1::uuid, $2::uuid, $3::uuid, 1)`, systemID, secondID, membershipID); err != nil {
		t.Fatalf("new fill: %v", err)
	}
	hold, err := holder.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `set local deadlock_timeout = '20ms'`); err != nil {
		t.Fatalf("deadlock timeout: %v", err)
	}
	key := storage.ExportSlotPositionLockKey(systemID, secondID)
	if _, err := hold.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		t.Fatalf("position lock: %v", err)
	}
	if err := mk.Commit(ctx); err != nil {
		t.Fatalf("commit maker: %v", err)
	}

	// The delete now holds the label lock, sees the new fill, and finds its
	// slot busy. Wait until it is queued on that slot.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := hold.QueryRow(ctx, `select count(*) from pg_locks where locktype = 'advisory' and not granted
			and ((classid::bigint << 32) | objid::bigint) = hashtextextended($1, 0)`, key).Scan(&n); err != nil {
			t.Fatalf("watch: %v", err)
		}
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the delete never queued on the new slot")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The holder now asks for the label lock, as an assign does. If the delete
	// were waiting for the slot under it, this would be a deadlock.
	herr := storage.ExportLockLabelRecompute(ctx, hold)
	if herr == nil {
		herr = hold.Commit(ctx)
	}
	derr := <-done
	if isDeadlock(herr) || isDeadlock(derr) {
		t.Fatalf("the delete waited for a slot under the label lock: holder %v, delete %v", herr, derr)
	}
	if herr != nil || derr != nil {
		t.Fatalf("holder %v, delete %v", herr, derr)
	}
	var left int
	if err := maker.QueryRow(ctx, `select count(*) from slot_fill where system_id = $1::uuid`, systemID).Scan(&left); err != nil {
		t.Fatalf("count fills: %v", err)
	}
	if left != 0 {
		t.Errorf("fills left = %d, want both ended", left)
	}
}
