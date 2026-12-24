package devseed

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// PusherRole is the role the simulated pusher holds: telemetry:push and
// nothing else. An operator row, not an official one: no install ships it.
const PusherRole = "telemetry-pusher"

// GrantPusher makes service a user that may push telemetry as the one
// component componentID and do nothing else: the pusher role, the service, and
// its one grant, scoped to that component alone. Where the component's records
// land is its relationships' to say, never this grant's.
// Idempotent; its token is the lab's to set on each run
// (storage.SetMachineToken).
func GrantPusher(ctx context.Context, gw storage.Gateway, actorID, service, componentID string) error {
	if err := gw.EnsureRole(ctx, actorID, storage.Role{
		Name: PusherRole, Permissions: []string{"telemetry:push"}, Label: "Telemetry pusher",
		Description: "An integration that only reports data: pushes telemetry as the components its grant scopes, and reads nothing else.",
	}); err != nil {
		return fmt.Errorf("devseed: pusher role: %w", err)
	}
	id, err := gw.EnsureMachine(ctx, actorID, service)
	if err != nil {
		return fmt.Errorf("devseed: pusher %s: %w", service, err)
	}
	_, err = gw.CreateGrant(ctx, actorID, id, storage.GrantSpec{
		Role: PusherRole, ScopeKind: "component", ScopeID: componentID, ScopeOp: scope.OpSelf,
	}, scope.Set{All: true})
	if err != nil && !errors.Is(err, storage.ErrGrantExists) {
		return fmt.Errorf("devseed: grant pusher %s: %w", service, err)
	}
	return nil
}

// pusherRow is a service of a plan that sends its own data (#3633): the index
// of its component in the plan's components, and the systems it speaks for.
type pusherRow struct {
	Comp    int
	Systems []string
}

// recordKeysOf is the record keys a driver's service names its systems by in
// what it pushes: those of each type it provides that routes values.
func recordKeysOf(sp *driver.Spec) []string {
	var keys []string
	for _, p := range sp.Provides {
		if t, ok := relationship.ByName(p.Type); ok && t.Has(relationship.BehaviorRoutesValues) && p.RecordKey != nil {
			keys = append(keys, p.RecordKey.Key)
		}
	}
	return keys
}

// seedPlanPushers seeds each service that sends its own data as an installer
// would: a user of the component's name that may push as that component and do
// nothing else (GrantPusher), and a relationship for each system it speaks
// for, of the type its driver provides (a booking service schedules its systems),
// on the record key its driver declares, whose value is the
// system's name, the id the simulator's world gives the place. Its token is
// the lab's to mint per run, so none is set here. It returns how many it
// seeded.
func seedPlanPushers(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, sysIDs map[string]string) (int, error) {
	if len(rows.Pushers) == 0 {
		return 0, nil
	}
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	drivers := map[string]string{}
	for _, p := range fleetProducts() {
		drivers[p.Name] = p.Driver
	}
	for _, pr := range rows.Pushers {
		c, id := rows.Components[pr.Comp], compIDs[pr.Comp]
		sp, err := fleetDriverSpec(drivers[c.Product])
		if err != nil {
			return 0, fmt.Errorf("devseed: pusher %s: %w", c.Key, err)
		}
		keys := recordKeysOf(sp)
		if len(keys) == 0 {
			return 0, fmt.Errorf("devseed: pusher %s: driver %s provides no relationship with a record key", c.Key, drivers[c.Product])
		}
		if err := GrantPusher(ctx, gw, actorID, c.Name, id); err != nil {
			return 0, err
		}
		for _, sys := range pr.Systems {
			sysID, ok := sysIDs[sys]
			if !ok {
				return 0, fmt.Errorf("devseed: pusher %s speaks for system %q, which the plan does not seed", c.Key, sys)
			}
			for _, key := range keys {
				if err := seedRecord(ctx, gw, actorID, recordTypeOf(sp, key), id, key, sys, relationship.KindSystem, sysID, sc); err != nil {
					return 0, fmt.Errorf("devseed: relate %s %s=%s to its system: %w", c.Key, key, sys, err)
				}
			}
		}
	}
	return len(rows.Pushers), nil
}
