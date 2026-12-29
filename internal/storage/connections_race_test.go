package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// waitForLock returns once n sessions wait for a lock, and fails the test if
// done answers first: what it runs did not wait.
func waitForLock(t *testing.T, probe *pgx.Conn, n int, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var waiting int
		if err := probe.QueryRow(context.Background(), `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Error(err)
			return
		}
		if waiting >= n {
			return
		}
		select {
		case err := <-done:
			t.Errorf("it did not wait: %v", err)
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Errorf("%d sessions wait for a lock, want %d", waiting, n)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Two writers each write half of a loop. The second waits until the first has
// committed, sees its link, and is refused.
func TestTwoWritersCannotCloseALoopBetweenThem(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "a", "b")
	link := func(from, to string) storage.ExportConnection {
		return storage.ExportConnection{Kind: connection.KindNetworkLink, From: r.ids[from], To: r.ids[to], By: "hand"}
	}
	second := make(chan error, 1)
	first := link("a", "b")
	first.BeforeCommitting = func() {
		go func() {
			_, _, err := r.gw.ExportWriteConnection(r.ctx, r.actor, link("b", "a"))
			second <- err
		}()
		waitForLock(t, r.conn, 1, second)
	}
	if _, _, err := r.gw.ExportWriteConnection(r.ctx, r.actor, first); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	if err := <-second; !errors.Is(err, storage.ErrConnectionLoop) {
		t.Errorf("the second writer = %v, want ErrConnectionLoop", err)
	}
	same(t, "connections", r.live(t), "a>b network-link > hand")
}

// Accepting a move and deleting the component it moves take the same rows from
// opposite ends, and Postgres stops one of them. That one runs again, so
// neither person gets an error for the other's work.
func TestAcceptingAMoveWhileItsComponentIsDeletedRunsAgain(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "cam")
	if err := r.create("cam", storagetest.Link{Upstream: "sw", Kind: connection.KindNetworkLink, Port: "ge1"}); err != nil {
		t.Fatal(err)
	}
	proposal := scalar(t, r.conn, `insert into dependency_proposal (component_id, upstream_id, kind, outlet, port, source, evidence, proposed_at, observed_at)
		values ('`+r.ids["cam"]+`', '`+r.ids["sw"]+`', 'path', '', 'ge3', 'switch-tables', '[]', now(), now()) returning id::text`)
	// Another writer holds the lock on network links, so the accept stops
	// halfway, with the proposal's row in hand.
	held, err := connectDSN(t, r.dsn).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended('connection:network', 0))`); err != nil {
		t.Fatal(err)
	}
	accepted, deleted := make(chan error, 1), make(chan error, 1)
	go func() {
		_, _, err := r.gw.AcceptDependencyProposal(r.ctx, r.actor, proposal, storagetest.LinkScopes(r.all))
		accepted <- err
	}()
	waitForLock(t, r.conn, 1, accepted)
	if t.Failed() {
		return
	}
	go func() {
		deleted <- r.gw.DeleteComponent(r.ctx, r.actor, "cam", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all})
	}()
	waitForLock(t, r.conn, 2, deleted)
	if t.Failed() {
		return
	}
	// Postgres looks for a deadlock once, a second after a wait starts. Past
	// that, the accept is the one that finds it, unless the host is slow.
	time.Sleep(1200 * time.Millisecond)
	if err := held.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	// Whichever one Postgres stops runs again: the accept then finds its
	// component gone, or the delete then removes what the accept moved.
	if err := <-accepted; err != nil && !errors.Is(err, storage.ErrProposalNotFound) {
		t.Errorf("the accept = %v, want done, or ErrProposalNotFound when its component went first", err)
	}
	if err := <-deleted; err != nil {
		t.Errorf("the delete = %v, want done", err)
	}
	same(t, "connections", r.live(t))
	checkEdges(t, r.conn)
}
