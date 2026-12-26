package evalbench

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The platform fleet (#3756): one meeting platform is linked to every system
// and fills a slot on each, the way one cloud serves a whole company. Midway
// through the measured window it goes down, and later comes back. One alarm
// then reaches every system at once, the widest a single change reaches. The
// run times how long that takes, and how long a person's edit to one of those
// systems waits meanwhile.

const (
	// platformProductName and platformName are the service the platform fleet adds.
	platformProductName = "evalbench-platform"
	platformName        = "evalbench-platform"
	// platformSlot is the slot it fills on a standard that asks for none of its
	// component type itself, as a lab's meeting rooms do.
	platformSlot = "evalbench-meeting-service"
	platformType = "ucc-service"
	// platformRule is the shipped rule that says a system's service is down.
	platformRule = "service-outage"
	// platformEditEvery is how often one system is edited around the outage.
	platformEditEvery = 250 * time.Millisecond
)

// PlatformSeed is what the platform fleet cost to build.
type PlatformSeed struct {
	// Systems is how many systems have the platform in a slot.
	Systems int `json:"systems"`
	// LinkMs is the time of one link, and SlotFillMs of the write that gave a
	// standard the slot, filling it on every system built to it. Both are empty
	// on a fleet that was reused.
	LinkMs     Latency `json:"link"`
	SlotFillMs Latency `json:"slot_fill"`
}

// PlatformOutage is what the platform going down, and coming back, did.
type PlatformOutage struct {
	Systems int          `json:"systems"`
	Down    PlatformTurn `json:"down"`
	Up      PlatformTurn `json:"up"`
	// EditsBefore are the edits to one system after another before the
	// platform went down, and EditsDuring from then until it was back.
	EditsBefore Latency `json:"edits_before"`
	EditsDuring Latency `json:"edits_during"`
}

// PlatformTurn is the platform going down or coming back.
type PlatformTurn struct {
	// AtS is when, in seconds of the measured window.
	AtS float64 `json:"at_s"`
	// WriteMs is the write that raised or cleared the platform's alarm.
	WriteMs float64 `json:"write_ms"`
	// AllMs is from that write's commit until every system had raised its own
	// alarm, or cleared it. Reached is how many had when the wait ended.
	AllMs   float64 `json:"all_ms"`
	Reached int     `json:"reached"`
}

// seedPlatform links the platform to every system of the fleet at dsn, then
// gives each standard in use (and each system with none) the slot it fills.
// Once: a fleet that has them is reused.
func seedPlatform(ctx context.Context, dsn string) (PlatformSeed, error) {
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return PlatformSeed{}, err
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return PlatformSeed{}, err
	}
	defer func() { _ = conn.Close(ctx) }()
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	var platform string
	err = conn.QueryRow(ctx, `select id::text from component where name = $1`, platformName).Scan(&platform)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: platformProductName, Label: "Bench platform",
			Kind: string(storage.ProductService), ComponentType: platformType}); err != nil {
			return PlatformSeed{}, fmt.Errorf("evalbench: the platform's product: %w", err)
		}
		product := platformProductName
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: platformName, ProductName: &product}, all, all, all, all, all)
		if err != nil {
			return PlatformSeed{}, fmt.Errorf("evalbench: the platform: %w", err)
		}
		platform = c.ID
	case err != nil:
		return PlatformSeed{}, fmt.Errorf("evalbench: the platform: %w", err)
	}
	type unlinked struct {
		id       string
		standard *string
		linked   bool
	}
	rows, err := conn.Query(ctx, `select s.id::text, s.standard_id::text,
			exists (select 1 from manages_relationship r where r.upstream_component_id = $1::uuid and r.downstream_system_id = s.id and r.ended_at is null)
		from system s left join system_type st on st.id = s.system_type_id
		where not (st.namespace is not distinct from 'builtin' and st.name is not distinct from 'platform') order by s.id`, platform)
	if err != nil {
		return PlatformSeed{}, fmt.Errorf("evalbench: the platform's systems: %w", err)
	}
	systems, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (u unlinked, err error) {
		err = r.Scan(&u.id, &u.standard, &u.linked)
		return u, err
	})
	if err != nil {
		return PlatformSeed{}, fmt.Errorf("evalbench: the platform's systems: %w", err)
	}
	var links, slots []time.Duration
	type owner struct{ kind, id string }
	have := map[owner]bool{}
	var owners []owner
	for _, s := range systems {
		o := owner{"system", s.id}
		if s.standard != nil {
			o = owner{"standard", *s.standard}
		}
		if !have[o] {
			have[o], owners = true, append(owners, o)
		}
		if s.linked {
			continue
		}
		t := time.Now()
		if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: platform, DownstreamKind: "system",
			Downstream: s.id, Key: recordKey, Value: s.id, By: "seed"}, sc); err != nil {
			return PlatformSeed{}, fmt.Errorf("evalbench: link the platform to system %s: %w", s.id, err)
		}
		links = append(links, time.Since(t))
	}
	// The platform reports each system it is linked to, as its first poll would:
	// a link never reported fills nothing.
	if _, err := conn.Exec(ctx, `insert into manages_relationship_live (relationship_id, last_reported_at, presence_written)
		select id, now(), 'live' from manages_relationship where upstream_component_id = $1::uuid on conflict (relationship_id) do nothing`, platform); err != nil {
		return PlatformSeed{}, fmt.Errorf("evalbench: report the platform's records: %w", err)
	}
	for _, o := range owners {
		var there bool
		if err := conn.QueryRow(ctx, `select exists (select 1 from system_slot l join system_slot_type a on a.slot_id = l.id join component_type t on t.id = a.component_type_id
			where t.name = $1 and l.owner_kind = $2 and coalesce(l.standard_id, l.system_id) = $3::uuid)`,
			platformType, o.kind, o.id).Scan(&there); err != nil {
			return PlatformSeed{}, fmt.Errorf("evalbench: the platform's slots: %w", err)
		}
		if there {
			continue
		}
		t := time.Now()
		if _, err := gw.SetSystemSlot(ctx, "", o.kind, o.id, storage.SystemSlotSpec{Name: platformSlot, Label: "Meeting service", AcceptedTypes: []string{platformType}}); err != nil {
			return PlatformSeed{}, fmt.Errorf("evalbench: the platform's slot on %s %s: %w", o.kind, o.id, err)
		}
		slots = append(slots, time.Since(t))
	}
	// It is alone in each slot: a lab's own platform beside it would cover for it.
	if _, err := conn.Exec(ctx, `delete from slot_fill f using manages_relationship r where r.id = f.manages_relationship_id and r.upstream_component_id <> $1::uuid`, platform); err != nil {
		return PlatformSeed{}, fmt.Errorf("evalbench: take the lab's own services out of their slots: %w", err)
	}
	out := PlatformSeed{LinkMs: Summarize(links), SlotFillMs: Summarize(slots)}
	if err := conn.QueryRow(ctx, `select count(distinct f.system_id) from slot_fill f join manages_relationship r on r.id = f.manages_relationship_id
		where r.upstream_component_id = $1::uuid`, platform).Scan(&out.Systems); err != nil {
		return PlatformSeed{}, fmt.Errorf("evalbench: count the platform's slots: %w", err)
	}
	if out.Systems != len(systems) {
		return PlatformSeed{}, fmt.Errorf("evalbench: the platform fills a slot on %d of %d systems", out.Systems, len(systems))
	}
	return out, nil
}

// platformTimes is when the platform goes down and when it comes back, on a
// measured window of that many seconds: a quarter of the way in, and at three
// eighths, so it is back before a burst midway.
func platformTimes(window int) (down, up time.Duration) {
	w := time.Duration(window) * time.Second
	return w / 4, w * 3 / 8
}

// runPlatform takes the platform down and brings it back, while it edits one
// system after another, and returns what it timed. from is the measured
// window's start, and wait is how much longer than its turn each change may take
// to reach every system (Config.platformWait).
func runPlatform(ctx context.Context, dsn string, from time.Time, window int, wait time.Duration) (*PlatformOutage, error) {
	// A gateway of its own: its statements are a person's and an outpost's, and
	// count in none of the evaluators' figures.
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return nil, err
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(ctx, `select f.system_id::text, l.name from slot_fill f join system_slot l on l.id = f.slot_id join manages_relationship r on r.id = f.manages_relationship_id
		join component c on c.id = r.upstream_component_id where c.name = $1 order by md5(f.system_id::text)`, platformName)
	if err != nil {
		return nil, fmt.Errorf("evalbench: the platform's systems: %w", err)
	}
	type served struct{ ID, Slot string }
	systems, err := pgx.CollectRows(rows, pgx.RowToStructByPos[served])
	if err != nil {
		return nil, fmt.Errorf("evalbench: the platform's systems: %w", err)
	}
	if len(systems) == 0 {
		return nil, errors.New("evalbench: the platform fills no slot")
	}
	out := &PlatformOutage{Systems: len(systems)}
	all := scope.Set{All: true}
	var before, during []time.Duration
	edits := 0
	// edit sets the input one system expects on the platform's slot. It takes
	// the locks an edit of a system's slots takes and moves no alarm.
	edit := func(into *[]time.Duration) error {
		input := fmt.Sprintf("bench-%d", edits)
		on := systems[edits%len(systems)]
		t := time.Now()
		if err := gw.SetSlotOverride(ctx, "", on.ID, on.Slot, storage.SlotOverrideSpec{ExpectedInput: &input}, all, all); err != nil {
			return fmt.Errorf("evalbench: edit a system the platform serves: %w", err)
		}
		*into = append(*into, time.Since(t))
		edits++
		return nil
	}
	// until edits on, a turn every platformEditEvery, until the time comes.
	until := func(at time.Time, into *[]time.Duration) error {
		for time.Now().Before(at) {
			if err := edit(into); err != nil {
				return err
			}
			select {
			case <-time.After(min(platformEditEvery, max(0, time.Until(at)))):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	// reached is how many systems have an open alarm that names the platform.
	reached := func() (n int, err error) {
		err = conn.QueryRow(ctx, `select count(distinct a.system_id) from alarm a join system_event_rule r on r.id = a.system_event_rule_id and r.name = $1
			join alarm_slot s on s.alarm_id = a.id join component c on c.id = s.component_id and c.name = $2
			where a.cleared_at is null`, platformRule, platformName).Scan(&n)
		if err != nil {
			return 0, fmt.Errorf("evalbench: count the systems the platform's outage reached: %w", err)
		}
		return n, nil
	}
	// follow edits on while the turn spreads, until done counts every system or
	// the limit comes.
	follow := func(turn *PlatformTurn, limit time.Time, count func(int) int) error {
		start := time.Now()
		for {
			n, err := reached()
			if err != nil {
				return err
			}
			turn.Reached, turn.AllMs = count(n), round2(float64(time.Since(start))/float64(time.Millisecond))
			if turn.Reached == len(systems) || !time.Now().Before(limit) {
				return nil
			}
			if err := until(minTime(time.Now().Add(platformEditEvery), limit), &during); err != nil {
				return err
			}
		}
	}
	downAt, upAt := platformTimes(window)
	select {
	case <-time.After(time.Until(from)):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := until(from.Add(downAt), &before); err != nil {
		return nil, err
	}
	turn := func(t *PlatformTurn, write func() error) error {
		start := time.Now()
		if err := write(); err != nil {
			return err
		}
		t.AtS, t.WriteMs = round2(start.Sub(from).Seconds()), round2(float64(time.Since(start))/float64(time.Millisecond))
		return nil
	}
	var alarm *storage.Alarm
	if err := turn(&out.Down, func() (err error) {
		alarm, err = gw.RaiseAlarm(ctx, "", platformName, storage.AlarmSpec{Severity: "high", Message: "The platform is down", DedupKey: "evalbench-platform"})
		return err
	}); err != nil {
		return nil, fmt.Errorf("evalbench: take the platform down: %w", err)
	}
	if err := follow(&out.Down, from.Add(upAt+wait), func(n int) int { return n }); err != nil {
		return nil, err
	}
	if err := until(from.Add(upAt), &during); err != nil {
		return nil, err
	}
	if err := turn(&out.Up, func() error { return gw.ClearAlarm(ctx, "", platformName, alarm.ID) }); err != nil {
		return nil, fmt.Errorf("evalbench: bring the platform back: %w", err)
	}
	// It has as long to come back as it was down.
	if err := follow(&out.Up, from.Add(upAt+upAt-downAt+wait), func(n int) int { return len(systems) - n }); err != nil {
		return nil, err
	}
	out.EditsBefore, out.EditsDuring = Summarize(before), Summarize(during)
	return out, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
