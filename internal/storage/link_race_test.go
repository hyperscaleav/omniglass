package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A link made by hand waits for the record's own row before it takes the lock
// every manages link shares (#3889), as an approval does. The other way round,
// it would hold up every such link behind one round of the match, and could
// deadlock with an approval.
func TestALinkByHandHoldsItsRecordBeforeTheLockEveryLinkShares(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	// A round of the match holds the record.
	made := r.blockedBy(`select 1 from service_record where value = 'd1' for update`, func() error {
		_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
			Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
		return err
	})
	if r.count(`select count(*) from pg_locks where locktype = 'advisory' and granted and database = (select oid from pg_database where datname = current_database())
		and ((classid::bigint << 32) | objid::bigint) = hashtextextended('relationship:manages', 0)`) != 0 {
		t.Error("it holds the lock every manages link shares while it waits for its record")
	}
	r.must(made())
}

// blockedBy runs act while another session holds what sql locks, and returns once
// act waits for it. The function it returns lets go and gives act's answer.
func (r *matchRig) blockedBy(sql string, act func() error) (release func() error) {
	r.t.Helper()
	other, err := pgx.Connect(r.ctx, r.dsn)
	r.must(err)
	r.t.Cleanup(func() { _ = other.Close(context.Background()) })
	held, err := other.Begin(r.ctx)
	r.must(err)
	_, err = held.Exec(r.ctx, sql)
	r.must(err)
	done := make(chan error, 1)
	go func() { done <- act() }()
	deadline := time.Now().Add(20 * time.Second)
	for r.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`) == 0 {
		select {
		case err := <-done:
			r.t.Fatalf("it did not wait for what is held: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			r.t.Fatal("it never waited for what is held")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return func() error {
		r.must(held.Rollback(r.ctx))
		return <-done
	}
}

// An approved move takes the lock every manages link shares before the row of
// the link it ends.
func TestAMoveTakesTheLockEveryLinkSharesBeforeTheOldLink(t *testing.T) {
	t.Parallel()
	r, a := moveRig(t)
	approved := r.blockedBy(`select pg_advisory_xact_lock(hashtextextended('relationship:manages', 0))`, func() error { return r.approve(a.ID, "").Err })
	if r.count(`select count(*) from (select 1 from manages_relationship where ended_at is null for update skip locked) l`) != 1 {
		t.Error("it holds the link it will end while it waits")
	}
	r.must(approved())
	r.wantLink("moved", "cloud", "d1", "codec-2 by proposal")
}

// An approved re-point is between two records of a service. It takes both in the
// order a round of the match takes a round's records, so the two never each hold
// what the other waits for.
func TestARePointHoldsBothRecordsInTheMatchsOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.match()
	a := r.only("a new ID")
	approved := r.blockedBy(`select 1 from service_record where value = 'd1' for update`, func() error { return r.approve(a.ID, "").Err })
	if r.count(`select count(*) from (select 1 from service_record where value = 'd2' for update skip locked) s`) != 1 {
		t.Error("it holds the later record while it waits for the earlier one")
	}
	r.must(approved())
	r.wantLink("re-pointed", "cloud", "d2", "codec-1 by proposal")
	r.wantLink("re-pointed", "cloud", "d1", "")
}

// A person links a record while a round that read it with no link is running.
// The round does not write its proposal back over the link, so ending the link
// before the next round offers nothing.
func TestARoundInFlightDoesNotOfferARecordLinkedMeanwhile(t *testing.T) {
	// Serial: it acts inside a round through a package-level hook, which another
	// test's rounds would run too.
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.only("proposed")
	linked := false
	restore := storage.FailMatchRoundsOf(func(services []string) error {
		if linked || len(services) == 0 {
			return nil
		}
		linked = true
		_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
			Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
		return err
	})
	defer restore()
	// One round, which reads the record, sees it linked, and writes.
	_, err := r.conn.Exec(r.ctx, `delete from match_due`)
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `insert into match_due (service_id, key_id, value) select service_id, key_id, value from service_record`)
	r.must(err)
	_, err = storage.MatchOneRound(r.ctx, r.gw)
	r.must(err)
	if !linked {
		t.Fatal("no round read the record")
	}
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	r.none("ended before the next round")
}
