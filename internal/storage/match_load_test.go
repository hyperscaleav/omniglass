package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What the matching pass does under load (#3760): a value many things share,
// more records than the unmatched list holds, a round that fails, and
// landings that run beside it.

// fleet makes n components at a location named prefix1 to prefixN, each
// reporting value as its serial number, with % in it replaced by the
// component's number.
func (r *matchRig) fleet(prefix string, n int, location, value string) {
	r.t.Helper()
	_, err := r.conn.Exec(r.ctx, `insert into component (name, product_id, location_id)
		select $3 || n, (select id from product where name = 'generic-device'), $2::uuid from generate_series(1, $1::int) n`, n, r.ids[location], prefix)
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
		select now(), 'component', id, (select id from property_type where name = 'serial-number'),
			to_jsonb(replace($2::text, '%', substr(name, length($1::text) + 1))), 'observed', 'snmp'
		from component where name like $1 || '%'`, prefix, value)
	r.must(err)
	// Each is what the component's own outpost read.
	_, err = r.conn.Exec(r.ctx, `update match_value v set polled = true from component c where c.id = v.component_id and c.name like $1 || '%'`, prefix)
	r.must(err)
}

// hearsMany lands one batch of a service's records, each with the serial
// number serial gives it, every one of them unmatched.
func (r *matchRig) hearsMany(service string, values []string, serial func(string) string) error {
	now := time.Now()
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter()}
	for _, v := range values {
		b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: r.ids[service], Key: "ucc-device-id", Value: v,
			Fields: map[string]string{"serial-number": serial(v)}})
		b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: r.ids[service], Key: "ucc-device-id", Value: v,
			Count: 1, FirstAt: now, LastAt: now})
	}
	_, err := r.gw.LandBatch(r.ctx, b)
	return err
}

func numbered(prefix string, from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, from+i)
	}
	return out
}

// A value hundreds of records and components share, such as N/A, is looked up
// once, never record by component: the pass finishes well inside the clock's
// time, the records it cannot tell apart wait in Unmatched, and another
// service's record links in the same pass.
func TestASharedValueIsLookedUpOnce(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.location("south", "")
	r.at("bad", "platform", "north")
	r.at("good", "platform", "south")
	r.fleet("n-", 700, "north", "N/A")
	r.at("codec", "", "south")
	r.match()
	r.must(r.hearsMany("bad", numbered("a", 1, 700), func(string) string { return "N/A" }))
	r.says("codec", "serial-number", "SN1")
	r.hears("good", "ucc-device-id", "g1", "serial-number=SN1")
	ctx, done := context.WithTimeout(r.ctx, 30*time.Second) // the clock's recordMatchTimeout
	defer done()
	start := time.Now()
	res, err := r.gw.MatchRecords(ctx)
	r.must(err)
	t.Logf("700 records x 700 components, all N/A: %+v in %v", res, time.Since(start).Round(time.Millisecond))
	r.wantLink("another service's record", "good", "g1", "codec by match")
	r.wantFound("a shared value", "bad", "a1", storage.MatchSeveral, storage.MatchCountedMost+1)
	r.wantFound("a shared value", "bad", "a700", storage.MatchSeveral, storage.MatchCountedMost+1)
	if n := r.count(`select count(*) from match_due`); n != 0 {
		t.Errorf("%d marks left after the pass", n)
	}
}

// A round that fails is split until the marks that fail it are found, and
// those are set aside and said in the log: the rest of the queue goes on.
func TestAFailingRoundNeverBlocksTheQueue(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("bad", "platform", "")
	r.at("good", "platform", "")
	r.at("codec", "", "")
	r.says("codec", "serial-number", "SN1")
	r.hears("good", "ucc-device-id", "g1", "serial-number=SN1")
	r.hears("bad", "ucc-device-id", "b1", "serial-number=SN2")
	bad := r.ids["bad"]
	restore := storage.FailMatchRoundsOf(func(services []string) error {
		if slices.Contains(services, bad) {
			return errors.New("a round that fails")
		}
		return nil
	})
	res := r.match()
	restore()
	r.wantLink("the record in the same round", "good", "g1", "codec by match")
	if res.SetAside == 0 {
		t.Errorf("%+v: nothing set aside", res)
	}
	if n := r.count(`select count(*) from match_due where tries > 0`); n == 0 {
		t.Error("the failing marks were not kept to try again")
	}
	// Set aside, they are tried again once their time comes.
	r.wantFound("set aside", "bad", "b1", "", 0)
	r.must(r.conn.QueryRow(r.ctx, `update match_due set held_until = now() - interval '1 second' returning 1`).Scan(new(int)))
	r.match()
	r.wantFound("tried again", "bad", "b1", storage.MatchNone, 0)
}

// A service that reports more records than its unmatched list holds still has
// every one of them matched: the list's bound is what a person sees, not what
// the pass looks at.
func TestEveryRecordIsMatchedPastTheUnmatchedBound(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "north")
	r.at("codec", "", "north")
	r.says("codec", "serial-number", "SN-mine")
	values := numbered("a", 10000, storage.UnmatchedBound+500)
	mine := values[len(values)-1]
	serial := func(v string) string {
		if v == mine {
			return "SN-mine"
		}
		return "SN-other-" + v
	}
	r.must(r.hearsMany("cloud", values, serial))
	r.match()
	r.wantLink("the last of 1,524 records", "cloud", mine, "codec by match")
	if n := r.count(`select count(*) from service_record`); n != len(values) {
		t.Errorf("%d records kept, want all %d", n, len(values))
	}
}

// Landings and the pass run side by side and never deadlock: each takes the
// rows both write in one order. This is a load test, not a proof: it never
// failed on the code before the pass took its locks in order, since the two
// rarely meet in the wrong order by chance. A lock order one of them breaks
// is proved by TestALandingLocksItsRecordsInOneOrder, which forces the
// meeting; this one shows the two run together at volume without a failure.
func TestTheMatchAndLandingsNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "north")
	r.fleet("n-", 4000, "north", "SN-%")
	r.match()
	serial := func(v string) string { return "SN-" + v[1:] }
	var mu sync.Mutex
	failed := map[string]int{}
	note := func(who string, err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		failed[who+": "+err.Error()]++
	}
	for k := range 10 {
		up := numbered("a", k*400+1, 400)
		down := slices.Clone(up)
		slices.Reverse(down)
		r.must(r.hearsMany("cloud", up, serial))
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				for range 4 {
					err := r.hearsMany("cloud", down, serial)
					if errors.Is(err, storage.ErrFanoutStale) {
						// The batch lane resolves again and lands it then.
						err = nil
					}
					note("land", err)
				}
			})
		}
		wg.Go(func() {
			for range 4 {
				_, err := r.gw.MatchRecords(r.ctx)
				note("match", err)
			}
		})
		wg.Wait()
	}
	r.match()
	for e, n := range failed {
		t.Errorf("%d times: %s", n, e)
	}
	if n := r.count(`select count(*) from manages_relationship where ended_at is null`); n != 4000 {
		t.Errorf("linked %d of 4000", n)
	}
}

// A mark that names every service (a location moved), or every record of one
// service (it moved), is split into one mark a record before a round reads
// it, so a round too big to finish in time is split in two until it does:
// every record is matched, and nothing is set aside for good.
func TestABroadMarkIsSplitSoATooBigRoundCanBe(t *testing.T) {
	// Serial: it makes rounds fail through a package-level hook, which another
	// test that sets it would undo, and which would fail that test's rounds.
	const records, most = 600, 100
	for _, mark := range []string{"every service", "one service"} {
		r := newMatchRig(t)
		r.location("north", "")
		r.at("cloud", "platform", "north")
		r.fleet("n-", records, "north", "SN-%")
		r.must(r.hearsMany("cloud", numbered("a", 1, records), func(v string) string { return "SN-" + v[1:] }))
		_, err := r.conn.Exec(r.ctx, `delete from match_due`)
		r.must(err)
		if mark == "every service" {
			_, err = r.conn.Exec(r.ctx, `insert into match_due default values`)
		} else {
			_, err = r.conn.Exec(r.ctx, `insert into match_due (service_id) values ($1)`, r.ids["cloud"])
		}
		r.must(err)
		cloud := r.ids["cloud"]
		// A round that reads more than most of cloud's records takes too long.
		restore := storage.FailMatchRoundsOf(func(services []string) error {
			n := 0
			for _, s := range services {
				if s == cloud {
					n++
				}
			}
			if n > most {
				return errors.New("canceling statement due to statement timeout")
			}
			return nil
		})
		res := r.match()
		restore()
		if res.SetAside != 0 {
			t.Errorf("%s: %d marks set aside", mark, res.SetAside)
		}
		if n := r.count(`select count(*) from manages_relationship where ended_at is null`); n != records {
			t.Errorf("%s: linked %d of %d", mark, n, records)
		}
	}
}

// A landing takes the locks on the records it writes in one sorted pass, as
// the matching pass does, so neither waits on the other while holding a row
// the other wants. Here another transaction holds d1 and then takes d2, as
// the pass takes them in order; the landing marks d2 heard and gives d1 a
// field it never said before. The landing is run again when it loses a
// deadlock, so the test counts the deadlocks.
func TestALandingLocksItsRecordsInOneOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	_, err := r.conn.Exec(r.ctx, `update service_record set heard_at = now() - interval '2 days' where value = 'd2'`)
	r.must(err)
	holder, err := pgx.Connect(r.ctx, r.dsn)
	r.must(err)
	defer func() { _ = holder.Close(r.ctx) }()
	tx, err := holder.Begin(r.ctx)
	r.must(err)
	defer func() { _ = tx.Rollback(r.ctx) }()
	take := func(value string) error {
		_, err := tx.Exec(r.ctx, `select 1 from service_record where service_id = $1 and value = $2 for update`, r.ids["cloud"], value)
		return err
	}
	// A landing that loses a deadlock is run again and lands, so what is
	// counted is the deadlock itself.
	deadlocks := func() int {
		return r.count(`select deadlocks::int from pg_stat_database where datname = current_database()`)
	}
	before := deadlocks()
	r.must(take("d1"))
	landed := make(chan error, 1)
	go func() {
		now := time.Now()
		b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter()}
		for _, v := range []string{"d1", "d2"} {
			f := map[string]string{"serial-number": "SN" + v[1:]}
			if v == "d1" {
				f["mac-address"] = "M1"
			}
			b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: r.ids["cloud"], Key: "ucc-device-id", Value: v, Fields: f})
			b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: r.ids["cloud"], Key: "ucc-device-id", Value: v, Count: 1, FirstAt: now, LastAt: now})
		}
		_, err := r.gw.LandBatch(r.ctx, b)
		landed <- err
	}()
	// Wait until the landing waits on d1.
	for deadline := time.Now().Add(20 * time.Second); ; {
		if r.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the landing never waited on d1")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := take("d2"); err != nil {
		t.Fatalf("taking d2 after d1 while a landing waits: %v", err)
	}
	r.must(tx.Commit(r.ctx))
	if err := <-landed; err != nil {
		t.Fatalf("the landing: %v", err)
	}
	if n := deadlocks() - before; n != 0 {
		t.Errorf("%d deadlocks between the landing and a transaction that takes d1 then d2", n)
	}
}

// The pass holds the rows a landing also writes in the landing's order: the
// unmatched records of the records it links, then the records, each sorted.
// Here another transaction holds the unmatched d2. The pass, which takes d1
// before d2, waits on it holding the unmatched d1 and no record yet; once d2
// is let go it links both.
func TestThePassLocksItsRecordsInOneOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "north")
	r.fleet("n-", 2, "north", "SN-%")
	r.match()
	r.must(r.hearsMany("cloud", []string{"d2", "d1"}, func(v string) string { return "SN-" + v[1:] }))
	holder, err := pgx.Connect(r.ctx, r.dsn)
	r.must(err)
	defer func() { _ = holder.Close(r.ctx) }()
	tx, err := holder.Begin(r.ctx)
	r.must(err)
	defer func() { _ = tx.Rollback(r.ctx) }()
	_, err = tx.Exec(r.ctx, `select 1 from unmatched_record where upstream_component_id = $1 and value = 'd2' for update`, r.ids["cloud"])
	r.must(err)
	matched := make(chan error, 1)
	go func() {
		_, err := r.gw.MatchRecords(r.ctx)
		matched <- err
	}()
	for deadline := time.Now().Add(20 * time.Second); ; {
		if r.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pass never waited on the unmatched d2")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// What the pass holds, asked without waiting: a row it holds is refused.
	held := func(table, column, value string) bool {
		_, err := r.conn.Exec(r.ctx, `select 1 from `+table+` where `+column+` = $1 and value = $2 for update nowait`, r.ids["cloud"], value)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return true
		}
		r.must(err)
		return false
	}
	if !held("unmatched_record", "upstream_component_id", "d1") {
		t.Error("the pass waits on the unmatched d2 without holding d1, which comes first")
	}
	for _, v := range []string{"d1", "d2"} {
		if held("service_record", "service_id", v) {
			t.Errorf("the pass holds the record %s before every unmatched record it needs", v)
		}
	}
	r.must(tx.Commit(r.ctx))
	if err := <-matched; err != nil {
		t.Fatalf("the pass: %v", err)
	}
	if n := r.count(`select count(*) from manages_relationship where ended_at is null`); n != 2 {
		t.Errorf("linked %d of 2 records", n)
	}
}
