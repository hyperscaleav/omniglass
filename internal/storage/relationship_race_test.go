package storage_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// deliver lands one sample of disp-1's record zr-race as the ingest does: it
// resolves the record, lands the sample on what the record is about or keeps
// it as unmatched, and on any failure that is no refusal (a stale batch, a
// series another batch is starting) is redelivered and resolves again, for up
// to a minute: the relationship changes every few milliseconds here, so on a
// slow host dozens of deliveries in a row can each meet a newer one. It
// returns the system the sample landed on, "" when it was unmatched.
func (f fanFixture) deliver(id string, value float64) (string, error) {
	ctx, key := context.Background(), storage.IdentityKey{Key: "ucc-room-id", Value: "zr-race"}
	var last error
	tries := 0
	for giveUp := time.Now().Add(time.Minute); time.Now().Before(giveUp); tries++ {
		res, err := f.gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{f.managedBy: {key}})
		if err != nil {
			return "", err
		}
		b, on := storage.IngestBatch{BatchID: id, Writer: storage.PushWriter()}, ""
		if o, ok := res[f.managedBy].Owners[key]; ok {
			on = o.ID
			b.Fanned = &storage.FannedRows{Writer: storage.FanoutWriter(f.managedBy), Relationships: []string{o.RelationshipID},
				Metrics: []storage.MetricSampleWrite{{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: value, Source: "disp-1/http", Record: recordOf(res[f.managedBy], key)}}}
		} else {
			now := time.Now().UTC()
			b.Unmatched = []storage.UnmatchedRecordWrite{{ManagedByID: f.managedBy, Key: key.Key, Value: key.Value, Count: 1, FirstAt: now, LastAt: now}}
		}
		if _, err = f.gw.LandBatch(ctx, b); err == nil {
			return on, nil
		}
		if storage.IsRefusedWrite(err) {
			return "", err
		}
		last = err
	}
	return "", fmt.Errorf("not landed in a minute, after %d deliveries: %w", tries, last)
}

// TestNoValueIsLostOrDoubledWhileItsRelationshipChanges: while a record's
// relationship is made, ended and made again to another system, every value
// the service reports lands exactly once: on one of the two systems, or
// counted once in the service's unmatched records. Once the last end has
// committed, not one more lands.
func TestNoValueIsLostOrDoubledWhileItsRelationshipChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	// Each relationship made lets go of the record's unmatched row, count and
	// all, so what was let go is added up in the same transaction.
	for _, sql := range []string{
		`create table let_go (n bigint)`,
		`create function keep_let_go() returns trigger language plpgsql as $$ begin insert into let_go values (old.heard_count); return null; end $$`,
		`create trigger keep_let_go after delete on unmatched_record for each row execute function keep_let_go()`,
	} {
		mustExec(t, f.conn, sql)
	}
	// Each sender sends at least this many, and goes on until the batches have
	// met the changes both ways, or a minute has passed.
	const senders, each = 4, 40
	var sent, onSystem, kept atomic.Int64
	giveUp := time.Now().Add(time.Minute)
	stop := make(chan struct{})
	var changes sync.WaitGroup
	changes.Add(1)
	var changeErr error
	var last string
	// Every other change comes after a few milliseconds, whatever is in flight.
	// The ones between wait until a value landed on what stands now. On a busy
	// host a batch can take longer than those milliseconds from reading the
	// relationship to landing, and is then rightly sent round again each time.
	// A relationship that stays up and is still not met in a minute fails below.
	meet := func(i int, count *atomic.Int64) {
		time.Sleep(5 * time.Millisecond)
		if i%4 > 1 {
			return
		}
		for was := count.Load(); count.Load() == was; time.Sleep(time.Millisecond) {
			select {
			case <-stop:
				return
			default:
			}
		}
	}
	go func() {
		defer changes.Done()
		for i := 0; ; i++ {
			r, err := f.gw.CreateRelationship(context.Background(), f.actor, storage.RelationshipSpec{Type: "manages", Upstream: "disp-1",
				DownstreamKind: "system", Downstream: []string{"room-a", "room-b"}[i%2], Key: "ucc-room-id", Value: "zr-race"}, allRelScopes())
			if err != nil {
				changeErr = err
				return
			}
			last = r.ID
			meet(i, &onSystem)
			if err := f.gw.EndRelationship(context.Background(), f.actor, last, allRelScopes()); err != nil {
				changeErr = err
				return
			}
			select {
			case <-stop:
				return
			default:
			}
			meet(i, &kept)
		}
	}()
	var senderWG sync.WaitGroup
	errs := make(chan error, senders)
	for s := range senders {
		senderWG.Add(1)
		go func() {
			defer senderWG.Done()
			for i := 0; i < each || (onSystem.Load() == 0 || kept.Load() == 0) && time.Now().Before(giveUp); i++ {
				on, err := f.deliver(fmt.Sprintf("race-%d-%d", s, i), float64(1_000_000*s+i))
				if err != nil {
					errs <- err
					return
				}
				sent.Add(1)
				if on == "" {
					kept.Add(1)
				} else {
					onSystem.Add(1)
				}
			}
		}()
	}
	senderWG.Wait()
	close(stop)
	changes.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if changeErr != nil {
		t.Fatal(changeErr)
	}

	landed := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric where source = 'disp-1/http'`)
	distinct := f.count(t, `select count(distinct value) from `+storagetest.MetricRows+` metric where source = 'disp-1/http'`)
	unmatched := f.count(t, `select (coalesce((select sum(n) from let_go), 0) + coalesce((select sum(heard_count) from unmatched_record), 0))::int`)
	t.Logf("%d values landed, %d unmatched", landed, unmatched)
	if landed != distinct {
		t.Errorf("%d rows hold %d values: one landed twice", landed, distinct)
	}
	if landed+unmatched != int(sent.Load()) {
		t.Errorf("%d values landed and %d are unmatched, want the %d sent", landed, unmatched, sent.Load())
	}
	if landed == 0 || unmatched == 0 {
		t.Errorf("%d landed and %d unmatched: the changes never met the batches, so this proves nothing", landed, unmatched)
	}
	// The last relationship has ended: nothing more lands.
	if on, err := f.deliver("after", 9999); err != nil || on != "" {
		t.Errorf("a value after the relationship ended landed on %q (%v), want it unmatched", on, err)
	}
}
