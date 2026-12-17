package devseed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// A plan's webhook sender (#1747) is a service that speaks for systems, a
// component of its own: a meeting platform account whose rooms are the
// systems it covers (the whole fleet's, #2790). It seeds as that component,
// one webhook endpoint of the driver its simulator profile names (server
// hosted, so on no outpost), a signing secret minted for this seed alone, and
// one observation relationship per system (#3633), on the record the driver's
// room identity names by the system's name. The simulator learns the observed
// names and adds each as a room, so its report names every system. The account
// keeps the rooms its profile ships with too, and those wait in the platform's
// list of unmatched records (#1756). Everything is read from the profile and the driver spec: nothing
// here knows the platform by name.

// senderRow is a sender of a plan: the index of its component in the plan's
// components, and the systems it speaks for.
type senderRow struct {
	Comp    int
	Systems []string
	// Service is a sender that is also a polled service (#2790): the
	// service's seed observes its records (rooms and devices), so the sender seeds
	// only its endpoint and signing secret.
	Service bool
}

// plannedSender is one sender's seed, decided before any row: the driver of
// its endpoint, the input that takes the signing secret, the secret's name
// and type, and the key its record of each system is named on.
type plannedSender struct {
	Comp       int    // index into the plan's components
	Component  string // that component's plan key, the sender's name
	Driver     string
	Input      string
	Secret     string
	SecretType string
	Key        string
	Systems    []string
}

// senderPlans plans every sender of a plan from its profile's named driver.
// Pure: profileFor and specOf are the catalogs it reads.
func senderPlans(rows planRows, profileFor func(product string) (spec.Definition, bool), specOf func(id string) (*driver.Spec, error)) ([]plannedSender, error) {
	out := make([]plannedSender, 0, len(rows.Senders))
	for _, sr := range rows.Senders {
		c := rows.Components[sr.Comp]
		prof, ok := profileFor(c.Product)
		if !ok || prof.WebhookFace() == nil || prof.WebhookFace().Driver == "" {
			return nil, fmt.Errorf("devseed: sender %s: profile %s names no webhook driver", c.Key, c.Product)
		}
		drv := prof.WebhookFace().Driver
		sp, err := specOf(drv)
		if err != nil {
			return nil, fmt.Errorf("devseed: sender %s: %w", c.Key, err)
		}
		if sp.Session == nil || sp.Session.Credential == "" {
			return nil, fmt.Errorf("devseed: sender %s: driver %s declares no session credential", c.Key, drv)
		}
		secretType := ""
		for _, in := range sp.Inputs {
			if in.Name == sp.Session.Credential && in.Kind == "secret" {
				secretType = in.SecretType
			}
		}
		if secretType == "" {
			return nil, fmt.Errorf("devseed: sender %s: driver %s credential %s is no typed secret input", c.Key, drv, sp.Session.Credential)
		}
		key, systems := "", sr.Systems
		if sr.Service {
			systems = nil
		} else if key, err = identityKeyOf(sp); err != nil {
			return nil, fmt.Errorf("devseed: sender %s: driver %s: %w", c.Key, drv, err)
		}
		out = append(out, plannedSender{
			Comp: sr.Comp, Component: c.Key, Driver: drv, Input: sp.Session.Credential,
			Secret: c.Key + "-signing", SecretType: secretType, Key: key, Systems: systems,
		})
	}
	return out, nil
}

// identityKeyOf is the one identity key a driver's listeners name.
func identityKeyOf(sp *driver.Spec) (string, error) {
	key := ""
	for _, l := range sp.Listeners {
		if l.RecordKey == nil {
			continue
		}
		if key != "" && key != l.RecordKey.Key {
			return "", fmt.Errorf("listeners name identity keys %s and %s, want one", key, l.RecordKey.Key)
		}
		key = l.RecordKey.Key
	}
	if key == "" {
		return "", fmt.Errorf("no listener names an identity")
	}
	return key, nil
}

// shippedSenders plans a plan's senders against the shipped simulator
// profiles and drivers.
func shippedSenders(rows planRows) ([]plannedSender, error) {
	if len(rows.Senders) == 0 {
		return nil, nil
	}
	cat, err := component.Catalog()
	if err != nil {
		return nil, fmt.Errorf("devseed: load simulator catalog: %w", err)
	}
	return senderPlans(rows, cat.ProfileFor, fleetDriverSpec)
}

// mintSecretValue is a fresh random value for one field of a signing secret.
// Each seed mints its own, so no run shares a key with another and none is
// written anywhere but the sealed secret.
func mintSecretValue() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("devseed: mint a signing key: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// seedPlanSenders seeds each planned sender's secret, endpoint and observation
// relationships,
// and returns how many it seeded.
func seedPlanSenders(ctx context.Context, gw storage.Gateway, actorID string, senders []plannedSender, compIDs []string, sysIDs map[string]string) (int, error) {
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	for _, s := range senders {
		st, err := gw.GetSecretType(ctx, s.SecretType)
		if err != nil {
			return 0, fmt.Errorf("devseed: sender %s: secret type %s: %w", s.Component, s.SecretType, err)
		}
		fields := make(map[string]string, len(st.Fields))
		for _, f := range st.Fields {
			if f.Type != "" && f.Type != "string" {
				return 0, fmt.Errorf("devseed: sender %s: secret type %s field %s is %s, which a seed cannot mint", s.Component, s.SecretType, f.Name, f.Type)
			}
			if fields[f.Name], err = mintSecretValue(); err != nil {
				return 0, err
			}
		}
		// A re-seed (#2932) keeps the key and the endpoint an earlier seed made.
		if _, err := gw.CreateSecret(ctx, actorID, storage.SecretSpec{
			Name: s.Secret, Label: s.Component + " webhook signing key", SecretType: s.SecretType,
			OwnerKind: "platform", Fields: fields,
		}, all, true); err != nil && !errors.Is(err, storage.ErrSecretExists) {
			return 0, fmt.Errorf("devseed: create the signing secret of %s: %w", s.Component, err)
		}
		comp, drv := compIDs[s.Comp], s.Driver
		if _, err := gw.CreateEndpoint(ctx, actorID, storage.EndpointSpec{
			Driver: &drv, Inputs: map[string]string{s.Input: s.Secret}, Label: "Room webhooks",
			Component: &comp, SecretRead: all, SecretBind: all, CanAdmin: true,
		}, all); err != nil && !errors.Is(err, storage.ErrEndpointExists) {
			return 0, fmt.Errorf("devseed: create the webhook endpoint of %s: %w", s.Component, err)
		}
		for _, sys := range s.Systems {
			id, ok := sysIDs[sys]
			if !ok {
				return 0, fmt.Errorf("devseed: sender %s speaks for system %q, which the plan does not seed", s.Component, sys)
			}
			if err := seedObservation(ctx, gw, actorID, comp, s.Key, sys, relationship.KindSystem, id, sc); err != nil {
				return 0, fmt.Errorf("devseed: observe the system of %s %s=%s: %w", s.Component, s.Key, sys, err)
			}
		}
	}
	return len(senders), nil
}

// serviceRow is a polled service of a plan (#2765): the index of its component
// in the plan's components, and the systems it covers.
type serviceRow struct {
	Comp    int
	Systems []string
}

// componentKeys are the identity keys a service's poll reads that name a
// component, not a system: the meeting platform's device id (#2790). Every
// other key a service reads names a room, which is a system. An installer
// knows which of a platform's ids are rooms and which are devices; this is
// where the seed is told.
var componentKeys = map[string]bool{"ucc-device-id": true}

// seedPlanServices makes the observation relationships of each polled service
// as an installer would, one per record its drivers' polls report (#3633): a
// room record (named by the system's name, the id the simulator's world gives
// the room) to its system, and a device record (named by the world's id for it,
// scenario.DeviceID) to the component the plan seeded for it, for each system
// the service covers. Omniglass learns
// which id is which from this configuration; the simulator names its rooms and
// devices by the same ids from its world. The service's own endpoints are the
// ordinary polled ones. It returns how many services it seeded.
func seedPlanServices(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, sysIDs map[string]string) (int, error) {
	if len(rows.Services) == 0 {
		return 0, nil
	}
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	drivers := map[string]string{}
	for _, p := range fleetProducts() {
		drivers[p.Name] = p.Driver
	}
	for _, sr := range rows.Services {
		c := rows.Components[sr.Comp]
		covers := map[string]bool{}
		for _, sys := range sr.Systems {
			covers[sys] = true
		}
		sp, err := fleetDriverSpec(drivers[c.Product])
		if err != nil {
			return 0, fmt.Errorf("devseed: service %s: %w", c.Key, err)
		}
		var keys []string
		for _, p := range sp.Polls {
			if p.Records != "" && p.RecordKey != nil {
				keys = append(keys, p.RecordKey.Key)
			}
		}
		if len(keys) == 0 && len(recordKeysOf(sp)) > 0 {
			continue // it sends its records itself (seedPlanPushers); its polls are its health check
		}
		if len(keys) == 0 {
			return 0, fmt.Errorf("devseed: service %s: driver %s has no poll reading records by an identity", c.Key, drivers[c.Product])
		}
		for _, key := range keys {
			if componentKeys[key] {
				for i, row := range rows.Components {
					// A camera or a microphone is the room's peripheral,
					// not a device the platform lists (#2865).
					if !scenario.PlatformManages(row.Platform) || !covers[row.System] {
						continue
					}
					if err := seedObservation(ctx, gw, actorID, compIDs[sr.Comp], key, scenario.DeviceID(row.Name), relationship.KindComponent, compIDs[i], sc); err != nil {
						return 0, fmt.Errorf("devseed: observe the component of %s %s=%s: %w", c.Key, key, row.Name, err)
					}
					// A platform whose driver says it manages the components it lists
					// manages each codec it lists, by the same id (#3633): it can
					// reboot one and set its volume when the codec's own polls
					// cannot.
					if row.Platform == "codec" && managesKey(sp, key) {
						if err := seedManagement(ctx, gw, actorID, compIDs[sr.Comp], key, scenario.DeviceID(row.Name), compIDs[i], sc); err != nil {
							return 0, fmt.Errorf("devseed: %s manages %s=%s: %w", c.Key, key, row.Name, err)
						}
					}
				}
				continue
			}
			for _, sys := range sr.Systems {
				id, ok := sysIDs[sys]
				if !ok {
					return 0, fmt.Errorf("devseed: service %s covers system %q, which the plan does not seed", c.Key, sys)
				}
				if err := seedObservation(ctx, gw, actorID, compIDs[sr.Comp], key, sys, relationship.KindSystem, id, sc); err != nil {
					return 0, fmt.Errorf("devseed: observe the system of %s %s=%s: %w", c.Key, key, sys, err)
				}
			}
		}
	}
	return len(rows.Services), nil
}

// managesKey says whether the driver declares a management relationship on
// records keyed by this key.
func managesKey(sp *driver.Spec, key string) bool {
	for _, p := range sp.Provides {
		if p.Type == relationship.TypeManagement && p.RecordKey != nil && p.RecordKey.Key == key {
			return true
		}
	}
	return false
}

// seedManagement makes the management relationship by which a platform
// reboots a component it lists and sets its volume, on the record that names
// the component (key=value), made by the seed so it writes no audit row. A
// re-seed finds the record already managed and keeps it.
func seedManagement(ctx context.Context, gw storage.Gateway, actorID, upstream, key, value, componentID string, sc storage.RelationshipScopes) error {
	_, err := gw.CreateRelationship(ctx, actorID, storage.RelationshipSpec{
		Type: relationship.TypeManagement, UpstreamKind: relationship.KindComponent, Upstream: upstream,
		DownstreamKind: relationship.KindComponent, Downstream: componentID, Key: key, Value: value, By: relationship.BySeed,
	}, sc)
	if errors.Is(err, storage.ErrRelationshipManaged) {
		return nil
	}
	return err
}

// seedObservation makes the observation relationship by which a service's
// record (key=value) lands on the system or component it describes. The
// downstream is named by its uuid, since a name is unique only within a
// location. The seed made it (by: seed), so it writes no audit row. A re-seed
// finds the record already observed and keeps it, whatever it points to now.
func seedObservation(ctx context.Context, gw storage.Gateway, actorID, upstream, key, value, downstreamKind, downstreamID string, sc storage.RelationshipScopes) error {
	_, err := gw.CreateRelationship(ctx, actorID, storage.RelationshipSpec{
		Type: relationship.TypeObservation, UpstreamKind: relationship.KindComponent, Upstream: upstream,
		DownstreamKind: downstreamKind, Downstream: downstreamID, Key: key, Value: value, By: relationship.BySeed,
	}, sc)
	if errors.Is(err, storage.ErrRelationshipRecordTaken) {
		return nil
	}
	return err
}
