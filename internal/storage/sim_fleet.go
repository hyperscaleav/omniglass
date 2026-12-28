package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// ComponentSimOutpost is the outpost whose simulator would serve a component (by
// its already-resolved id): the outpost of its first endpoint, by name, placed
// on one. Empty when no endpoint of the component is placed on an outpost, so
// nothing simulates it.
func (p *PG) ComponentSimOutpost(ctx context.Context, componentID string) (string, error) {
	outposts, err := p.simOutposts(ctx, []string{componentID})
	if err != nil || len(outposts) == 0 {
		return "", err
	}
	return outposts[0], nil
}

// simOutposts is every outpost the components' endpoints are placed on, the one
// the first-named endpoint is on first.
func (p *PG) simOutposts(ctx context.Context, ids []string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `select n.name from endpoint i `+placementForSQL("i", "pl", `select id from endpoint where component = any($1::uuid[])`)+`
		join outpost n on n.user_id = pl.outpost_id
		group by n.name order by min(i.name), n.name`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: sim outposts: %w", err)
	}
	outposts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: sim outposts: %w", err)
	}
	return outposts, nil
}

// SplitSimDevices is, for those of the components (by already-resolved id) whose
// endpoints are on more than one outpost, every simulation that answers for one
// of them on any. It is read over everything, to check a change against and
// never to hand a caller. A component has one placement of its own, so its
// endpoints are apart only where they name different outposts, and for the rest,
// nearly every component, this is one read of their endpoints.
func (p *PG) SplitSimDevices(ctx context.Context, ids []string) ([]SimDevice, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `
		select component::text from endpoint
		where component = any($1::uuid[]) and transport not in (`+pushTransportsSQL+`)
		group by component having count(distinct (coalesce(outpost_id::text, ''), pinned_to_server)) > 1`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: split sim devices: %w", err)
	}
	split, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: split sim devices: %w", err)
	}
	if len(split) == 0 {
		return nil, nil
	}
	outposts, err := p.simOutposts(ctx, split)
	if err != nil {
		return nil, err
	}
	placed, err := p.placedSimDevices(ctx, outposts)
	if err != nil {
		return nil, err
	}
	var out []SimDevice
	for _, name := range outposts {
		for _, d := range foldAliases(placed[name], func(string) bool { return true }) {
			if slices.ContainsFunc(split, d.AnswersFor) {
				out = append(out, d)
			}
		}
	}
	return out, nil
}

// SimAddressesInUse is every host an endpoint targets, so a new simulated
// device never takes an address another device already answers on. It
// returns hosts only, never the endpoints, and is the planner's input rather
// than a caller-visible read, so it is unscoped.
func (p *PG) SimAddressesInUse(ctx context.Context) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, `select distinct params->>'target' from endpoint where params ? 'target'`)
	if err != nil {
		return nil, fmt.Errorf("storage: sim addresses in use: %w", err)
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			return nil, fmt.Errorf("storage: scan sim address: %w", err)
		}
		used[TargetHost(target)] = true
	}
	return used, rows.Err()
}

// AuditSimOperation records an operation an operator fired at a simulated
// device (by its already-resolved id). The operation changes the simulated
// device, not the platform's data, so the audit row is the whole write.
func (p *PG) AuditSimOperation(ctx context.Context, actorID, componentID string, op any) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin audit sim operation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeAuditRes(ctx, tx, actorID, "fire", "sim_operation", componentID, nil, op); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// simAddressLockKey names the advisory lock that serializes handing out
// simulated addresses.
const simAddressLockKey = "omniglass.sim_address"

// WithSimAddressLock runs fn holding the lock every add of a simulated
// device takes around reading the addresses in use and creating the
// endpoint that claims one, so two adds at once cannot be handed the same
// address. The lock is a session advisory lock on a connection of its own,
// so fn's own writes run on their usual paths.
func (p *PG) WithSimAddressLock(ctx context.Context, fn func() error) error {
	return p.withSessionLock(ctx, simAddressLockKey, nil, fn)
}

// systemCountLockKey names the advisory lock that serializes the plan-limit
// check and the insert of a write that adds systems (#3434).
const systemCountLockKey = "omniglass.system_count"

// WithSystemCountLock runs fn holding the lock every write that adds systems
// takes around its max_systems check and its insert, so two creates at once
// cannot both read room for one more. Waiters queue in this process first, so
// they hold no connection while they wait, and the advisory lock then keeps
// other servers out too.
func (p *PG) WithSystemCountLock(ctx context.Context, fn func() error) error {
	return p.withSessionLock(ctx, systemCountLockKey, &p.systemCountMu, fn)
}

// withSessionLock runs fn holding a session advisory lock on a connection of
// its own. A non-nil mu is taken first, so waiters in this process do not each
// hold a pool connection while they wait for the lock.
func (p *PG) withSessionLock(ctx context.Context, key string, mu *sync.Mutex, fn func() error) error {
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("storage: acquire lock %s: %w", key, err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `select pg_advisory_lock(hashtext($1))`, key); err != nil {
		return fmt.Errorf("storage: take lock %s: %w", key, err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `select pg_advisory_unlock(hashtext($1))`, key)
	}()
	return fn()
}

// simAddressClaimKey names the transaction lock a driver attach to a
// simulated address takes, so two attaches at once see each other's row. It is
// not simAddressLockKey: the add route holds that one (on a connection of its
// own) while it creates its endpoints, and taking it again here would wait on
// itself.
const simAddressClaimKey = "omniglass.sim_address_claim"

// simBlock is the loopback block simulated devices answer on.
var simBlock = netip.MustParsePrefix("127.60.0.0/16")

// SimAddressTakenError is ErrSimAddressTaken with who holds the address. Its
// own text names the address only: the holder is another component, and
// naming it to a caller who cannot read it would leak that it exists, so the
// API names the holder only after a scoped read of it succeeds.
type SimAddressTakenError struct {
	Address  string
	Holder   string // the holder's name, empty for a planned address
	HolderID string // the holder's id, for that scoped read
}

func (e *SimAddressTakenError) Error() string {
	return fmt.Sprintf("%s: %s", ErrSimAddressTaken.Error(), e.Address)
}

func (e *SimAddressTakenError) Is(target error) bool { return target == ErrSimAddressTaken }

// claimSimAddress refuses a driver attach whose host is a simulated address
// another component's endpoint on the same outpost already targets (#2557).
// The add-a-component flow plans an address that reserves nothing, so two
// operators committing at once can each be handed the same one; the second
// attach to land is refused here, naming the address and the holder, and the
// flow plans again. A bare reachability probe is never refused: aimed at a
// simulated device it is that device's alias (#2461). A host outside the
// simulated block is never a claim.
func claimSimAddress(ctx context.Context, tx pgx.Tx, outpostID string, component *string, params []byte) error {
	host := TargetHost(endpointTargetText(params))
	addr, err := netip.ParseAddr(host)
	if err != nil || !simBlock.Contains(addr) {
		return nil
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtext($1))`, simAddressClaimKey); err != nil {
		return fmt.Errorf("storage: take sim address claim lock: %w", err)
	}
	rows, err := tx.Query(ctx, `
		select c.name, c.id::text, i.params->>'target'
		from endpoint i `+placementForSQL("i", "pl", `select id from endpoint where driver_id is not null and params->>'target' like '127.60.%'`)+`
		join component c on c.id = i.component
		where pl.outpost_id = $1 and i.driver_id is not null
		  and ($2::uuid is null or i.component <> $2::uuid)
		  and i.params->>'target' like '127.60.%'
		order by c.name`, outpostID, component)
	if err != nil {
		return fmt.Errorf("storage: sim address holders: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var holder, holderID, target string
		if err := rows.Scan(&holder, &holderID, &target); err != nil {
			return fmt.Errorf("storage: scan sim address holder: %w", err)
		}
		if TargetHost(target) == host {
			return &SimAddressTakenError{Address: host, Holder: holder, HolderID: holderID}
		}
	}
	return rows.Err()
}

// SimAddressOutOfReachError is ErrSimAddressOutOfReach with the address. It
// carries nothing of the component that uses it, which the caller may not know.
type SimAddressOutOfReachError struct{ Address string }

func (e *SimAddressOutOfReachError) Error() string {
	return fmt.Sprintf("%s: %s", ErrSimAddressOutOfReach.Error(), e.Address)
}

func (e *SimAddressOutOfReachError) Is(target error) bool { return target == ErrSimAddressOutOfReach }

// simReach is what a caller aiming an endpoint may do: endpoints is the scope of
// the write itself (endpoint:create or endpoint:update), simulations their
// simulation:update. planned is EndpointSpec.SimAddressPlanned.
type simReach struct {
	endpoints, simulations scope.Set
	planned                bool
}

// simulatedHost is the simulated address an endpoint's params target, in its one
// plain spelling, or "" when they target none. The target is read every way a
// collector dials it: as host[:port], and as the authority of a URL.
func simulatedHost(params []byte) string {
	target := endpointTargetText(params)
	hosts := []string{strings.Trim(TargetHost(target), "[]")}
	if u, err := url.Parse("//" + target); err == nil {
		hosts = append(hosts, u.Hostname())
	}
	for _, h := range hosts {
		if addr, err := netip.ParseAddr(h); err == nil && simBlock.Contains(addr.Unmap()) {
			return addr.Unmap().String()
		}
	}
	return ""
}

// endpointTargetText is the target an endpoint's params name, or "". It takes
// the one key as the database reads it from the stored params.
func endpointTargetText(params []byte) string {
	var p map[string]any
	if err := json.Unmarshal(params, &p); err != nil {
		return ""
	}
	target, _ := p[targetParam].(string)
	return target
}

// checkSimAddressSpelling refuses a simulated address written any other way than
// plainly ([127.60.0.2]:22 or ::ffff:127.60.0.2, say), so each has one spelling
// and the checks and reads that compare them by text cannot miss one. It reads
// the target as stored, since splitting off a port drops the brackets.
func checkSimAddressSpelling(params []byte) error {
	host := simulatedHost(params)
	if got, _, _ := strings.Cut(endpointTargetText(params), ":"); host == "" || got == host {
		return nil
	}
	return fmt.Errorf("params.target: write the simulated address as %s", host)
}

// simAddressUsersSQL is the components, other than $2, with an endpoint aimed at
// the simulated address $1, read by endpoint_sim_host_idx, whose condition it
// repeats.
const simAddressUsersSQL = `
	select distinct component::text from endpoint
	where params->>'target' ~ '^127\.60\.[0-9]{1,3}\.[0-9]{1,3}(:|$)' and split_part(params->>'target', ':', 1) = $1
	  and component is not null and ($2::uuid is null or component <> $2::uuid)`

// checkSimAddressReach refuses an endpoint aimed at a simulated address that a
// component outside the caller's reach already uses (ADR-4076), since one
// simulation answers for every component at an address. Another component there
// is in reach when the caller's endpoint scope covers it and, for a caller who
// may change the simulation of the component they aim, their simulation:update
// covers it too. Every endpoint counts, a probe as much as an attach, and
// wherever it is placed, since a placement can change later. An address off the
// simulated block is never refused: real components may share one. An address
// planned as free is refused when any other component uses it by now.
func checkSimAddressReach(ctx context.Context, tx pgx.Tx, component *string, params []byte, reach simReach) error {
	host := simulatedHost(params)
	if host == "" {
		return nil
	}
	for _, set := range []scope.Set{reach.endpoints, reach.simulations} {
		if err := checkScopeWiring(set, componentConfig.resource); err != nil {
			return err
		}
	}
	// The lock a claim takes, so two writes at once see each other's row. Every
	// caller takes it.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtext($1))`, simAddressClaimKey); err != nil {
		return fmt.Errorf("storage: take sim address claim lock: %w", err)
	}
	if !reach.planned && reach.endpoints.All && (reach.simulations.All || reach.simulations.Empty()) {
		return nil
	}
	rows, err := tx.Query(ctx, simAddressUsersSQL, host, component)
	if err != nil {
		return fmt.Errorf("storage: components at sim address: %w", err)
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: components at sim address: %w", err)
	}
	if len(others) == 0 {
		return nil
	}
	if reach.planned {
		return &SimAddressTakenError{Address: host}
	}
	ids := slices.Clone(others)
	if component != nil {
		ids = append(ids, *component)
	}
	attach, err := inScopeIDs(ctx, tx, componentTable, others, reach.endpoints)
	if err != nil {
		return err
	}
	change, err := inScopeIDs(ctx, tx, componentTable, ids, reach.simulations)
	if err != nil {
		return err
	}
	changesOwn := component != nil && change[*component]
	for _, id := range others {
		if !attach[id] || (changesOwn && !change[id]) {
			return &SimAddressOutOfReachError{Address: host}
		}
	}
	return nil
}
