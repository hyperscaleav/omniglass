package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/jackc/pgx/v5"
)

// Driver is a catalog row naming the implementation that gets/emits/sets a
// product's signals (e.g. "Generic SNMP", "Kestrel Device API"): a stable id, the
// official flag, a label, a version string, and (since #813) the declarative
// spec body. It is a flat catalog like vendor: no tree. The catalog lists
// alphabetically by label; there is no ordering field.
type Driver struct {
	// ID is the uuid primary key, Name the renameable slug handle (ADR-0062).
	ID string
	// Namespace is who named the driver (#318): builtin for the platform's.
	Namespace string
	Name      string
	Label     string
	Version   string
	Official  bool
	// Spec is the declarative body (internal/driver, #813): data, not code,
	// validated against the catalogs at every write. Nil for a stub that has
	// not been authored yet; a stub cannot be attached.
	Spec      []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

// DriverPatch carries the mutable fields of a driver update; a nil field is
// left unchanged.
type DriverPatch struct {
	Label   *string
	Version *string
	Spec    []byte
	// Use is the caller's secret scopes. A spec edit that changes where the
	// driver's endpoints are collected (its collector, #3555) sends their
	// secrets to a new collector, which takes the right to bind them. The
	// zero value binds nothing, so such an edit is refused.
	Use SecretUse
	// Match is the caller's update scopes. Match lines given or changed let
	// each of the driver's services match where it is (guardServicesMatch,
	// #3760). The zero value covers nothing, so such an edit is refused.
	Match MatchUse
}

const driverCols = `id, name, coalesce(label, ''), version, official, spec, created_at, updated_at, namespace`

func scanDriver(row pgx.Row) (*Driver, error) {
	var d Driver
	if err := row.Scan(&d.ID, &d.Name, &d.Label, &d.Version, &d.Official, &d.Spec, &d.CreatedAt, &d.UpdatedAt, &d.Namespace); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpsertDriver installs or updates a driver by id, the boot-seed phase's write.
// Idempotent: re-seeding the same id updates it in place, and re-derives the
// tasks of every endpoint attached through it in the same transaction
// (#823), so a spec a new binary ships reaches endpoints attached under the
// old one. A re-seed that changes nothing writes nothing: the upsert's update
// applies only when a field differs, and the re-derive runs only when it did,
// so a boot does not walk every attached endpoint.
func (p *PG) UpsertDriver(ctx context.Context, d Driver) error {
	// A shipped driver validates against builtin, the catalog it shipped with: an
	// operator's same-named key never decides whether a release boots (#1432).
	ns := ""
	if d.Official {
		ns = NamespaceBuiltin
	}
	if err := p.validateDriverSpecIn(ctx, d.Spec, ns); err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	return p.upsertDriver(ctx, d, false)
}

// upsertDriver writes a validated driver. lock takes the placement lock up
// front; without it the write starts unlocked and restarts with it if, once it
// holds the driver row, the collector it writes is not the one stored.
func (p *PG) upsertDriver(ctx context.Context, d Driver, lock bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin upsert driver %q: %w", d.Name, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A new collector moves the driver's endpoints (#3555), so that write holds
	// the placement lock and announces whatever moved. A write that keeps the
	// collector, which is every boot that changes nothing, takes no lock and
	// reads no placement. The boot seed has no caller to hold secret:bind, so
	// it asks no guard.
	var existing, storedCollector *string
	if err := tx.QueryRow(ctx, `select id::text, collector from driver where namespace = case when $2 then 'builtin' else 'local' end and name = $1`, d.Name, d.Official).Scan(&existing, &storedCollector); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	var reachBefore *placementReachSet
	if existing != nil && (lock || collectorOf(storedCollector) != specCollector(d.Spec)) {
		if err := lockPlacementWrite(ctx, tx); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
		if reachBefore, err = driverReach(ctx, tx, *existing); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
	}
	prior, err := priorDriverSpec(ctx, tx, `namespace = case when $2 then 'builtin' else 'local' end and name = $1`, d.Name, d.Official)
	if err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	// The row is now locked, so its collector is current: another server may
	// have changed it since the read above. A write that would change it
	// without the placement lock starts again with the lock.
	if existing != nil && reachBefore == nil {
		var current *string
		if err := tx.QueryRow(ctx, `select collector from driver where id = $1`, *existing).Scan(&current); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
		if collectorOf(current) != specCollector(d.Spec) {
			_ = tx.Rollback(ctx)
			return p.upsertDriver(ctx, d, true)
		}
	}
	var id string
	err = tx.QueryRow(ctx, `
		insert into driver (namespace, name, label, version, official, spec)
		values (case when $4 then 'builtin' else 'local' end, $1, $2, $3, $4, $5)
		on conflict (namespace, name) do update
			set label = excluded.label,
			    version      = excluded.version,
			    official     = excluded.official,
			    spec         = excluded.spec,
			    updated_at   = now()
		where driver.label is distinct from excluded.label
		   or driver.version is distinct from excluded.version
		   or driver.official is distinct from excluded.official
		   or driver.spec is distinct from excluded.spec
		returning id`,
		d.Name, labelOrNull(d.Label), d.Version, d.Official, specOrNull(d.Spec)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // unchanged: nothing written, nothing to re-derive
	}
	if err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	if err := rederiveDriverTasks(ctx, tx, id); err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	if existing != nil {
		if err := p.noteDriverValues(ctx, tx, id, d.Name, prior, d.Spec); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
	}
	if err := syncMatchKeys(ctx, tx); err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	if err := announceOutpostsOf(ctx, tx, driverSpecOutpostsSQL, id, prior); err != nil {
		return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
	}
	if reachBefore != nil {
		reachAfter, err := driverReach(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
		if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
		if err := auditDriverMoves(ctx, tx, id, d.Name, reachBefore, reachAfter); err != nil {
			return fmt.Errorf("storage: upsert driver %q: %w", d.Name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit upsert driver %q: %w", d.Name, err)
	}
	return nil
}

// ListDrivers returns every driver, ordered alphabetically by label, with
// unlabelled rows last and the name breaking ties (#613; see ListVendors for why
// `nulls last` is written out).
func (p *PG) ListDrivers(ctx context.Context) ([]Driver, error) {
	rows, err := p.pool.Query(ctx, `select `+driverCols+` from driver order by label nulls last, name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list drivers: %w", err)
	}
	defer rows.Close()
	var out []Driver
	for rows.Next() {
		d, err := scanDriver(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan driver: %w", err)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// GetDriver resolves one driver by id. An unknown id is ErrTypeNotFound.
func (p *PG) GetDriver(ctx context.Context, id string) (*Driver, error) {
	d, err := scanDriver(p.pool.QueryRow(ctx, `select `+driverCols+` from `+refRows("driver", id)+` driver where `+catalogRefCol(id)+` = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get driver %q: %w", id, err)
	}
	return d, nil
}

// CreateDriver inserts a custom (official=false) driver and audits it. A
// duplicate id is ErrTypeExists.
func (p *PG) CreateDriver(ctx context.Context, actorID string, d Driver) (*Driver, error) {
	if err := ValidateName("driver", d.Name); err != nil {
		return nil, err
	}
	if err := p.validateDriverSpec(ctx, d.Spec); err != nil {
		return nil, err
	}
	d.Official = false
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create driver: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := tx.QueryRow(ctx, `
		insert into driver (name, label, version, official, spec)
		values ($1, $2, $3, false, $4)
		returning id, created_at, updated_at`,
		d.Name, labelOrNull(d.Label), d.Version, specOrNull(d.Spec)).
		Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrTypeExists
		}
		return nil, fmt.Errorf("storage: insert driver %q: %w", d.Name, err)
	}
	if err := syncMatchKeys(ctx, tx); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "driver", d.ID, nil, d); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create driver: %w", err)
	}
	return &d, nil
}

// UpdateDriver patches a custom driver's label, version or spec (nil fields
// unchanged) and audits it. Official rows are read-only (ErrTypeOfficial); an
// unknown id is ErrTypeNotFound. The tasks of every endpoint attached through
// it re-derive in the same transaction (#823; a version is baked into each
// task too), audited by the update's own row.
func (p *PG) UpdateDriver(ctx context.Context, actorID, id string, patch DriverPatch) (*Driver, error) {
	// Retried whole on a deadlock abort: it holds many components' rows.
	return retryDeadlock(ctx, func() (*Driver, error) { return p.updateDriverOnce(ctx, actorID, id, patch) })
}

func (p *PG) updateDriverOnce(ctx context.Context, actorID, id string, patch DriverPatch) (*Driver, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update driver: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A new spec can move the driver's endpoints (its collector, #3555): the
	// edit holds the placement lock from before its first row lock, like every
	// write that moves an endpoint.
	if patch.Spec != nil {
		if err := lockPlacementWrite(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := guardTypeMutable(ctx, tx, "driver", id); err != nil {
		return nil, err
	}
	before, err := catalogAuditImage(ctx, tx, "driver", id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: audit image driver %q: %w", id, err)
	}
	if patch.Spec != nil {
		if err := p.validateDriverSpec(ctx, patch.Spec); err != nil {
			return nil, err
		}
	}
	prior, err := priorDriverSpec(ctx, tx, `id = (select id from `+refRows("driver", id)+` t where `+catalogRefCol(id)+` = $1)`, id)
	if err != nil {
		return nil, err
	}
	var reachBefore *placementReachSet
	var linesBefore []byte
	if patch.Spec != nil {
		if reachBefore, err = driverReach(ctx, tx, driverRowID(ctx, tx, id)); err != nil {
			return nil, err
		}
		if err := tx.QueryRow(ctx, `select `+driverMatchLinesSQL+` from driver where id = (select id from `+refRows("driver", id)+` t where `+catalogRefCol(id)+` = $1)`, id).Scan(&linesBefore); err != nil {
			return nil, fmt.Errorf("storage: read the driver's match lines: %w", err)
		}
	}
	setLabel, labelVal := labelPatch(patch.Label)
	d, err := scanDriver(tx.QueryRow(ctx, `
		update driver set
			label = case when $4::boolean then $2 else label end,
			version      = coalesce($3, version),
			spec         = coalesce($5, spec),
			updated_at   = now()
		where id = (select id from `+refRows("driver", id)+` t where `+catalogRefCol(id)+` = $1)
		returning `+driverCols,
		id, labelVal, patch.Version, setLabel, specOrNull(patch.Spec)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: update driver %q: %w", id, err)
	}
	if err := rederiveDriverTasks(ctx, tx, d.ID); err != nil {
		return nil, err
	}
	if patch.Spec != nil {
		if err := p.noteDriverValues(ctx, tx, d.ID, d.Name, prior, patch.Spec); err != nil {
			return nil, err
		}
	}
	if err := syncMatchKeys(ctx, tx); err != nil {
		return nil, err
	}
	// Match lines given or changed let each of its services match where it
	// is, which takes update there (#3760).
	if patch.Spec != nil {
		var changed bool
		if err := tx.QueryRow(ctx, `select spec @? '$.provides[*].match[*]' and `+driverMatchLinesSQL+` is distinct from $2::jsonb from driver where id = $1`,
			d.ID, linesBefore).Scan(&changed); err != nil {
			return nil, fmt.Errorf("storage: read the driver's match lines: %w", err)
		}
		if changed {
			if err := guardServicesMatch(ctx, tx, `p.driver_id = $1`, d.ID, patch.Match); err != nil {
				return nil, err
			}
		}
	}
	// A command type's delay was accepted on a target a driver reads as a
	// table (#2891), so this driver may not stop reading it.
	if left, err := recheckDelayedCommandTypes(ctx, tx); err != nil {
		return nil, err
	} else if left != "" {
		return nil, fmt.Errorf("%w: %s after this edit", ErrSpecInvalid, left)
	}
	if err := announceOutpostsOf(ctx, tx, driverSpecOutpostsSQL, d.ID, prior); err != nil {
		return nil, err
	}
	if reachBefore != nil {
		reachAfter, err := driverReach(ctx, tx, d.ID)
		if err != nil {
			return nil, err
		}
		if err := p.guardMovedSecrets(ctx, tx, reachBefore, reachAfter, patch.Use); err != nil {
			return nil, err
		}
		if err := claimMovedSimAddresses(ctx, tx, reachBefore, reachAfter); err != nil {
			return nil, err
		}
		if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
			return nil, err
		}
	}
	after, err := catalogAuditImage(ctx, tx, "driver", id)
	if err != nil {
		return nil, fmt.Errorf("storage: audit image driver %q: %w", id, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "driver", d.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update driver: %w", err)
	}
	return d, nil
}

// DeleteDriver removes a custom driver, refusing an official row
// (ErrTypeOfficial) or one an endpoint is attached through (ErrTypeInUse,
// backed by the endpoint.driver_id FK).
func (p *PG) DeleteDriver(ctx context.Context, actorID, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete driver: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardTypeMutable(ctx, tx, "driver", id); err != nil {
		return err
	}
	var inUse bool
	if err := tx.QueryRow(ctx, `select exists (
			select 1 from endpoint e join `+refRows("driver", id)+` d on d.id = e.driver_id
			where d.`+catalogRefCol(id)+` = $1)`, id).Scan(&inUse); err != nil {
		return fmt.Errorf("storage: driver in-use check %q: %w", id, err)
	}
	if inUse {
		return ErrTypeInUse
	}
	before, err := catalogAuditImage(ctx, tx, "driver", id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTypeNotFound
		}
		return fmt.Errorf("storage: audit image driver %q: %w", id, err)
	}
	if _, err := tx.Exec(ctx, `delete from driver where id = (select id from `+refRows("driver", id)+` t where `+catalogRefCol(id)+` = $1)`, id); err != nil {
		return fmt.Errorf("storage: delete driver %q: %w", id, err)
	}
	if left, err := recheckDelayedCommandTypes(ctx, tx); err != nil {
		return err
	} else if left != "" {
		return fmt.Errorf("%w: %s once it is gone", ErrTypeInUse, left)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "driver", auditImageID(before), before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete driver: %w", err)
	}
	return nil
}

// DriverKeyLists resolves the stars (#3069) and the identity (#4039) of each
// driver's spec along the search path: one catalog read for the lot, then the
// pure resolution per spec. A driver with no spec, or one that no longer
// parses, stars nothing and has the default identity.
func (p *PG) DriverKeyLists(ctx context.Context, drivers []Driver) (map[string]driver.KeyLists, error) {
	out := make(map[string]driver.KeyLists, len(drivers))
	cat, err := loadDriverCatalog(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	for _, d := range drivers {
		sp := parseEndpointSpec(d.Spec)
		lists := driver.KeyLists{Stars: []driver.ListedKey{}, Identity: sp.ResolveIdentity(cat), IdentityDefault: !sp.ListsIdentity()}
		if sp != nil {
			lists.Stars = sp.ResolveStars(cat)
		}
		out[d.ID] = lists
	}
	return out, nil
}

// driverRowID is the uuid of the driver a reference names ("" when none, which
// reads as no endpoints).
func driverRowID(ctx context.Context, q querier, ref string) string {
	var id string
	_ = q.QueryRow(ctx, `select id::text from `+refRows("driver", ref)+` t where `+catalogRefCol(ref)+` = $1`, ref).Scan(&id)
	return id
}

// driverReach reads the collectors of every endpoint attached through a
// driver, so a spec write that changes where they are collected (#3555) can be
// judged on what moved.
func driverReach(ctx context.Context, tx pgx.Tx, driverID string) (*placementReachSet, error) {
	if driverID == "" {
		return placementReachOf(ctx, tx, nil)
	}
	rows, err := tx.Query(ctx, `select id::text from endpoint where driver_id = $1`, driverID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the endpoints a driver collects: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan a driver's endpoint: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return placementReachOf(ctx, tx, ids)
}

// auditDriverMoves writes the one audit row a boot write of a driver owes when
// its new spec moved endpoints to another collector (#3555). There is no caller
// at boot, so the row is the system's (no actor). It names the driver, how many
// endpoints moved, and from which collector to which. A write that moved
// nothing writes nothing.
func auditDriverMoves(ctx context.Context, tx pgx.Tx, driverID, name string, before, after *placementReachSet) error {
	moved := before.movedTo(after)
	if len(moved) == 0 {
		return nil
	}
	collectorName := func(id *string) (string, error) {
		if id == nil {
			return "the server", nil
		}
		var n string
		if err := tx.QueryRow(ctx, `select name from outpost where user_id = $1`, *id).Scan(&n); err != nil {
			return "", fmt.Errorf("storage: name a collector: %w", err)
		}
		return n, nil
	}
	type leg struct{ from, to string }
	counts := map[leg]int{}
	for _, id := range moved {
		from, err := collectorName(before.collector[id])
		if err != nil {
			return err
		}
		to, err := collectorName(after.collector[id])
		if err != nil {
			return err
		}
		counts[leg{from, to}]++
	}
	var moves []map[string]any
	for l, n := range counts {
		moves = append(moves, map[string]any{"from": l.from, "to": l.to, "endpoints": n})
	}
	sort.Slice(moves, func(i, j int) bool {
		return fmt.Sprint(moves[i]["from"], moves[i]["to"]) < fmt.Sprint(moves[j]["from"], moves[j]["to"])
	})
	return writeAuditRes(ctx, tx, "", "move", "driver", driverID, nil,
		map[string]any{"driver": name, "endpoints_moved": len(moved), "moves": moves})
}

// collectorOf is a stored driver.collector as the placement reads it: only
// server sends endpoints to the server; absent and outpost both follow the
// outpost settings.
func collectorOf(c *string) string {
	if c != nil && *c == driver.CollectorServer {
		return driver.CollectorServer
	}
	return driver.CollectorOutpost
}

// specCollector is a spec's collector in the same terms (a spec that does not
// parse reads as outpost; the validator has already refused it).
func specCollector(spec []byte) string {
	var s struct {
		Collector string `json:"collector"`
	}
	_ = json.Unmarshal(spec, &s)
	return collectorOf(&s.Collector)
}
