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
}

// hearsMany lands one batch of a service's records, each with the serial
// number serial gives it, every one of them unmatched.
func (r *matchRig) hearsMany(service string, values []string, serial func(string) string) error {
	now := time.Now()
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter()}
	for _, v := range values {
		b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: r.ids[service], Key: "ucc-device-id", Value: v,
			Fields: map[string]string{"serial-number": serial(v)}})
		b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ObservedByID: r.ids[service], Key: "ucc-device-id", Value: v,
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
	r.wantFound("a shared value", "bad", "a1", storage.MatchSeveral, 2)
	r.wantFound("a shared value", "bad", "a700", storage.MatchSeveral, 2)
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
// rows both write in one order.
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
	if n := r.count(`select count(*) from observation_relationship where ended_at is null`); n != 4000 {
		t.Errorf("linked %d of 4000", n)
	}
}
