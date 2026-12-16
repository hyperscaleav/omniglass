package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A template start crossing a rename Postgres aborts as a deadlock is retried
// whole, not surfaced (#3333 review): the template's rule "dark" resolves to
// the catalog's "big-dark", so the start takes that name's lock shared after
// "dark"'s, outside the sorted order, while a rename of big-dark to dark holds
// big-dark and waits on dark. The rename here is a raw transaction taking the
// same locks in the same order.
func TestATemplateStartCrossingARenameIsRetriedOnDeadlock(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "big-dark", FireCriteria: sp(darkFire)})

	conn, rename := rawTx(t, f)
	defer conn.Close(f.ctx)
	if _, err := rename.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleNameLockKey("big-dark")); err != nil {
		t.Fatal(err)
	}

	started := make(chan error, 1)
	go func() {
		_, err := f.gw.CreateStandardFromTemplate(f.ctx, "", storage.StandardFromTemplate{
			Name: "retry-std", Label: "Retry",
			Slots: []storage.TemplateSlot{{SystemSlotSpec: storage.SystemSlotSpec{Name: "projection", ExpectedInput: "hdmi1"}}},
			Rules: []storage.SystemEventRuleSpec{
				{Name: "dark", FireCriteria: sp(darkFire), FireEventType: sp("rule-fired")},
				{Name: "blank", FireCriteria: sp(darkFire), FireEventType: sp("rule-fired"), Explains: []string{"dark"}},
			},
			RuleCreate: all, SystemUpdate: all,
		})
		started <- err
	}()
	// The start now holds dark shared and waits on big-dark.
	var startErr error
	if !lockWaitersOrDone(t, f.ctx, f.dsn, started, &startErr) {
		t.Fatalf("the start finished without waiting: %v", startErr)
	}
	renamed := make(chan error, 1)
	go func() {
		// The rename's second name lock: it closes the cycle, and whichever
		// Postgres aborts, the other goes on.
		_, err := rename.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleNameLockKey("dark"))
		_ = rename.Rollback(f.ctx)
		renamed <- err
	}()
	select {
	case startErr = <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the template start never finished")
	}
	var pgErr *pgconn.PgError
	if errors.As(startErr, &pgErr) && pgErr.Code == "40P01" {
		t.Fatalf("the template start surfaced a deadlock abort: %v", startErr)
	}
	if startErr != nil {
		t.Fatalf("the template start failed: %v", startErr)
	}
	<-renamed
}
