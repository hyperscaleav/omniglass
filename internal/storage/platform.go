package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The platform system (#1094, first built by #1625) is the one system that
// holds Omniglass's own parts: a component per outpost, and one per server
// (#1627). The boot seed creates it, of the reserved builtin system type
// `platform`, unplaced, so it resolves through the unplaced-root path and only
// an all-scope read sees it. Outpost registration owns each outpost's component in
// it. An operator may relabel either, and reshape neither: the Gateway refuses
// every rename, retype, move, delete, membership change or reclassify with one
// of the typed errors below.
const (
	// PlatformSystemName is the reserved system's name.
	PlatformSystemName = "platform"
	// platformTypeName is the reserved builtin system_type the platform system
	// has and no other system may take.
	platformTypeName = "platform"
	// OutpostProductName is the builtin product every outpost's platform component is.
	OutpostProductName = "omniglass-outpost"
	// ServerProductName is the builtin product every server's platform component
	// is.
	ServerProductName = "omniglass-server"
	// platformLockKey names the advisory lock the boot's platform step
	// serializes on.
	platformLockKey = "platform boot"
)

var (
	// ErrPlatformSystemReserved refuses an operator reshaping the platform
	// system: a rename, retype, standard, move, delete, or a child system.
	ErrPlatformSystemReserved = errors.New("storage: the platform system is reserved to Omniglass")
	// ErrPlatformTypeReserved refuses giving the platform system type to any
	// other system.
	ErrPlatformTypeReserved = errors.New("storage: the platform system type is reserved to the platform system")
	// ErrPlatformComponentReserved refuses an operator reshaping an outpost's or
	// a server's platform component: a rename, reclassify, move, delete, a
	// child, or a membership in an operator system.
	ErrPlatformComponentReserved = errors.New("storage: a platform component is reserved to the outpost or server it reports")
	// ErrPlatformMemberReserved refuses an operator changing the platform
	// system's membership: it holds outpost and server platform components and
	// nothing else.
	ErrPlatformMemberReserved = errors.New("storage: the platform system holds only outpost and server platform components")
	// ErrPlatformSystemMissing is a server's boot finding no platform system
	// to put its component in: the boot seed has not run on the database.
	ErrPlatformSystemMissing = errors.New("storage: the platform system is not seeded")
	// ErrPlatformComponentNameTaken refuses registering an outpost whose name an
	// operator's unplaced component already holds: the outpost's platform
	// component takes the outpost's name in the same unplaced bucket.
	ErrPlatformComponentNameTaken = errors.New("storage: an unplaced component already holds this outpost's name")
)

// platformSystemID returns the platform system's id, or nil when the boot
// seed has not created it (an unseeded database, which most gateway tests
// run on): outpost registration then creates no component, and the next boot's
// EnsurePlatform adopts the outpost.
func platformSystemID(ctx context.Context, q querier) (*string, error) {
	var id string
	err := q.QueryRow(ctx, `
		select s.id from system s join system_type st on st.id = s.system_type_id
		where st.namespace = 'builtin' and st.name = $1`, platformTypeName).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: read the platform system: %w", err)
	}
	return &id, nil
}

// isPlatformSystem reports whether systemID is the platform system.
func isPlatformSystem(ctx context.Context, q querier, systemID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `
		select exists(select 1 from system s join system_type st on st.id = s.system_type_id
			where s.id = $1 and st.namespace = 'builtin' and st.name = $2)`, systemID, platformTypeName).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: platform system check: %w", err)
	}
	return ok, nil
}

// isPlatformType reports whether typeID is the reserved platform system type.
func isPlatformType(ctx context.Context, q querier, typeID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `
		select exists(select 1 from system_type where id = $1 and namespace = 'builtin' and name = $2)`, typeID, platformTypeName).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: platform type check: %w", err)
	}
	return ok, nil
}

// platformComponentExists is the SQL predicate that the component $n is a
// outpost's or a server's platform component: the outpost or platform_server row
// names it, so nothing matches on names.
func platformComponentExists(n string) string {
	return `(exists(select 1 from outpost where platform_component_id = ` + n + `::uuid)
		or exists(select 1 from platform_server where platform_component_id = ` + n + `::uuid))`
}

// isPlatformComponent reports whether componentID is an outpost's or a server's
// platform component.
func isPlatformComponent(ctx context.Context, q querier, componentID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select `+platformComponentExists("$1"), componentID).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: platform component check: %w", err)
	}
	return ok, nil
}

// refusePlatformSystem is ErrPlatformSystemReserved for the platform system.
func refusePlatformSystem(ctx context.Context, q querier, systemID string) error {
	ok, err := isPlatformSystem(ctx, q, systemID)
	if err != nil {
		return err
	}
	if ok {
		return ErrPlatformSystemReserved
	}
	return nil
}

// refusePlatformType is ErrPlatformTypeReserved for the platform type.
func refusePlatformType(ctx context.Context, q querier, typeID string) error {
	ok, err := isPlatformType(ctx, q, typeID)
	if err != nil {
		return err
	}
	if ok {
		return ErrPlatformTypeReserved
	}
	return nil
}

// refusePlatformComponent is ErrPlatformComponentReserved for an outpost's or a
// server's platform component.
func refusePlatformComponent(ctx context.Context, q querier, componentID string) error {
	ok, err := isPlatformComponent(ctx, q, componentID)
	if err != nil {
		return err
	}
	if ok {
		return ErrPlatformComponentReserved
	}
	return nil
}

// createPlatformComponent gives the outpost named outpostName its platform
// component in the platform system systemID, inside tx, and names it on the
// outpost row. The component takes the outpost's name, unplaced like its system,
// classified as the builtin omniglass-outpost product with a generated label. Its
// membership is written directly, past addMemberTx's refusal of the platform
// system, because this is the one writer that system admits.
//
// adopt is the boot's adoption of an outpost registered before the platform: an
// operator's unplaced component that already holds the outpost's name cannot
// refuse a boot the way it refuses a registration, so the component takes
// the next free name (`<outpost>-2`). The outpost row names its component, so
// nothing reads the name back to find it.
func (p *PG) createPlatformComponent(ctx context.Context, tx pgx.Tx, actorID, outpostName, systemID string, adopt bool) (string, error) {
	name := outpostName
	if adopt {
		minted, _, err := generateName(ctx, tx, nameMint{stem: outpostName, bareFirst: true}, componentNameScope(nil, nil), nil)
		if err != nil {
			return "", fmt.Errorf("storage: name outpost %q's platform component: %w", outpostName, err)
		}
		name = minted
	}
	id, err := p.insertPlatformComponent(ctx, tx, actorID, name, OutpostProductName, systemID)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `update outpost set platform_component_id = $2 where name = $1`, outpostName, id); err != nil {
		return "", fmt.Errorf("storage: name outpost %q's platform component: %w", outpostName, err)
	}
	return id, nil
}

// insertPlatformComponent creates a platform component named name, a builtin
// product, unplaced, in the platform system systemID, inside tx, with a
// generated label and its audit row. Its membership is written directly,
// past addMemberTx's refusal of the platform system, because the platform's
// own boot and registration are the one writer that system admits. A name an
// unplaced component already holds is ErrPlatformComponentNameTaken.
func (p *PG) insertPlatformComponent(ctx context.Context, tx pgx.Tx, actorID, name, product, systemID string) (string, error) {
	var productID string
	if err := tx.QueryRow(ctx, `select id from product where namespace = 'builtin' and name = $1`, product).Scan(&productID); err != nil {
		return "", fmt.Errorf("storage: resolve the %s product: %w", product, err)
	}
	c, err := scanComponent(tx.QueryRow(ctx, `
		insert into component (name, label, parent_id, location_id, product_id, name_generated, ordinal, label_generated)
		values ($1, null, null, null, $2, false, null, true)
		returning `+componentCols, name, productID))
	if err != nil {
		if errors.Is(mapComponentWriteErr(err), ErrComponentExists) {
			return "", ErrPlatformComponentNameTaken
		}
		return "", fmt.Errorf("storage: create platform component %q: %w", name, err)
	}
	if _, err := tx.Exec(ctx, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by) values ($1, $2, true, 'hand')`, systemID, c.ID); err != nil {
		return "", fmt.Errorf("storage: join component %q to the platform system: %w", name, err)
	}
	// The platform system's rules read every component in it (#3696).
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{systemID}}); err != nil {
		return "", err
	}
	if c, err = scanComponent(tx.QueryRow(ctx, `select `+componentCols+` from component where id = $1`, c.ID)); err != nil {
		return "", fmt.Errorf("storage: re-read platform component: %w", err)
	}
	if c, err = p.stampComponentLabel(ctx, tx, c); err != nil {
		return "", err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "component", c.ID, nil, c); err != nil {
		return "", err
	}
	return c.ID, nil
}

// serverStemMax bounds a server component's stem so the ordinal a second
// server under the same stem mints ("-<n>") still fits the name rule.
const serverStemMax = MaxEntityNameLen - 10

// ServerComponentStem is the name stem a server booting under identity gives
// its platform component: the identity lowercased, every run of characters
// the name rule does not admit one hyphen, trimmed and bounded, or "server"
// when nothing is left. A stem that reads as a uuid (a name the rule refuses)
// is prefixed "server-".
func ServerComponentStem(identity string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(identity) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			hyphen = false
			continue
		}
		if !hyphen && b.Len() > 0 {
			b.WriteByte('-')
			hyphen = true
		}
	}
	stem := strings.Trim(b.String(), "-")
	if stem == "" {
		return "server"
	}
	if isUUID(stem) {
		stem = "server-" + stem
	}
	if len(stem) > serverStemMax {
		stem = strings.TrimRight(stem[:serverStemMax], "-")
	}
	return stem
}

// EnsureServerComponent is a server's boot step (#1627): it returns the
// platform component of the server booting under identity, creating it the
// first time that identity boots. The component is a builtin omniglass-server in
// the platform system, named for the identity's stem, minted past an
// unplaced name already held (`<stem>-2`). The platform_server row keys the
// identity to its component, so a restart finds its own and two servers
// whose identities share a stem get one each. It holds the boot's platform
// lock, so concurrent boots under one identity make one component. A
// database with no platform system is ErrPlatformSystemMissing: the boot
// seed runs first.
func (p *PG) EnsureServerComponent(ctx context.Context, identity string) (string, error) {
	if strings.TrimSpace(identity) == "" {
		return "", fmt.Errorf("storage: a server needs an identity to report under")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("storage: begin ensure server component: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, platformLockKey); err != nil {
		return "", fmt.Errorf("storage: lock the platform step: %w", err)
	}
	var id string
	err = tx.QueryRow(ctx, `select platform_component_id::text from platform_server where name = $1`, identity).Scan(&id)
	if err == nil {
		p.serverComponent.Store(&id)
		return id, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("storage: read server %q: %w", identity, err)
	}
	sysID, err := platformSystemID(ctx, tx)
	if err != nil {
		return "", err
	}
	if sysID == nil {
		return "", ErrPlatformSystemMissing
	}
	name, _, err := generateName(ctx, tx, nameMint{stem: ServerComponentStem(identity), bareFirst: true}, componentNameScope(nil, nil), nil)
	if err != nil {
		return "", fmt.Errorf("storage: name server %q's platform component: %w", identity, err)
	}
	if id, err = p.insertPlatformComponent(ctx, tx, "", name, ServerProductName, *sysID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `insert into platform_server (name, platform_component_id) values ($1, $2)`, identity, id); err != nil {
		return "", fmt.Errorf("storage: record server %q: %w", identity, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("storage: commit ensure server component: %w", err)
	}
	p.serverComponent.Store(&id)
	return id, nil
}

// EnsurePlatform is the boot seed's platform step: it creates the platform
// system if it is absent (of the reserved builtin type, which the seed's system
// types put in place first), then gives every outpost that has no platform
// component its component. Idempotent, so it runs on every boot; the second
// half adopts an outpost registered while the database had no platform system.
// A system an operator already named `platform` in the unplaced bucket keeps
// its name: the platform system takes the next free one (`platform-2`), found
// by its reserved type, never by its name.
func (p *PG) EnsurePlatform(ctx context.Context) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin ensure platform: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Two servers booting at once each read "no platform system" and "this
	// outpost has no component" before they write, so the step holds one lock
	// across both reads and their writes: the first boot creates and adopts,
	// the others wait, then find nothing to do.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, platformLockKey); err != nil {
		return fmt.Errorf("storage: lock the platform step: %w", err)
	}
	sysID, err := platformSystemID(ctx, tx)
	if err != nil {
		return err
	}
	if sysID == nil {
		var typeID string
		if err := tx.QueryRow(ctx, `select id from system_type where namespace = 'builtin' and name = $1`, platformTypeName).Scan(&typeID); err != nil {
			return fmt.Errorf("storage: the %s system type is not seeded: %w", platformTypeName, err)
		}
		// The name is minted in the unplaced bucket, bare first: `platform`,
		// or the next free `platform-<n>` when an operator's own system
		// already holds it, so a release meeting that system still boots.
		name, _, err := generateName(ctx, tx, systemMint(PlatformSystemName), systemNameScope(nil, nil), nil)
		if err != nil {
			return fmt.Errorf("storage: name the platform system: %w", err)
		}
		s, err := scanSystem(tx.QueryRow(ctx, `
			insert into system (name, label, system_type_id, name_generated, label_generated)
			values ($1, null, $2, false, true)
			returning `+systemCols, name, typeID))
		if err != nil {
			return fmt.Errorf("storage: create the platform system: %w", err)
		}
		if s, err = p.stampSystemLabel(ctx, tx, s); err != nil {
			return err
		}
		if err := writeAuditRes(ctx, tx, "", "create", "system", s.ID, nil, s); err != nil {
			return err
		}
		sysID = &s.ID
	}

	rows, err := tx.Query(ctx, `select name from outpost where platform_component_id is null order by name`)
	if err != nil {
		return fmt.Errorf("storage: list outposts without a platform component: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: list outposts without a platform component: %w", err)
	}
	for _, name := range names {
		if _, err := p.createPlatformComponent(ctx, tx, "", name, *sysID, true); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit ensure platform: %w", err)
	}
	return nil
}

// refusePlatformMembership guards every operator membership write: the
// platform system admits no member through it (outpost registration and a
// server's boot write their own membership directly), and a platform
// component joins no other system.
func refusePlatformMembership(ctx context.Context, q querier, systemID, componentID string) error {
	if ok, err := isPlatformSystem(ctx, q, systemID); err != nil {
		return err
	} else if ok {
		return ErrPlatformMemberReserved
	}
	return refusePlatformComponent(ctx, q, componentID)
}
