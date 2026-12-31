package devseed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/fleet"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// A plan's webhook sender (#1747) is a service that speaks for systems, a
// component of its own: a meeting platform account whose records are the
// systems it covers (the whole fleet's, #2790). It seeds as that component,
// one webhook endpoint of the driver its simulator profile names (server
// hosted, so on no outpost), a signing secret minted for this seed alone, and
// one relationship per system (#3633), of the type the driver provides on that
// record (manages unless it says otherwise), on the record the driver's room
// identity names by the system's name. The simulator learns the managed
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
	// service's seed relates its records (systems and components), so the sender seeds
	// only its endpoint and signing secret.
	Service bool
}

// plannedSender is one sender's seed, decided before any row: the driver of
// its endpoint, the input that takes the signing secret, the secret's name
// and type, the key its record of each system is named on, and the
// relationship type that record is placed by.
type plannedSender struct {
	Comp       int    // index into the plan's components
	Component  string // that component's plan key, the sender's name
	Driver     string
	Input      string
	Secret     string
	SecretType string
	Key        string
	RelType    string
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
			Secret: c.Key + "-signing", SecretType: secretType, Key: key, RelType: recordTypeOf(sp, key), Systems: systems,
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

// seedPlanSenders seeds each planned sender's secret, endpoint and the
// relationships that place its records, and returns how many it seeded.
func seedPlanSenders(ctx context.Context, gw storage.Gateway, actorID string, senders []plannedSender, compIDs []string, sysIDs map[string]string) (int, error) {
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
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
		}, all, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrSecretExists) {
			return 0, fmt.Errorf("devseed: create the signing secret of %s: %w", s.Component, err)
		}
		comp, drv := compIDs[s.Comp], s.Driver
		if _, err := gw.CreateEndpoint(ctx, actorID, storage.EndpointSpec{
			Driver: &drv, Inputs: map[string]string{s.Input: s.Secret}, Label: "Room webhooks",
			Component: &comp, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
		}, all); err != nil && !errors.Is(err, storage.ErrEndpointExists) {
			return 0, fmt.Errorf("devseed: create the webhook endpoint of %s: %w", s.Component, err)
		}
		for _, sys := range s.Systems {
			id, ok := sysIDs[sys]
			if !ok {
				return 0, fmt.Errorf("devseed: sender %s speaks for system %q, which the plan does not seed", s.Component, sys)
			}
			if err := seedRecord(ctx, gw, actorID, s.RelType, comp, s.Key, sys, relationship.KindSystem, id, sc); err != nil {
				return 0, fmt.Errorf("devseed: relate the system of %s %s=%s: %w", s.Component, s.Key, sys, err)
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

// seedPlanServices makes the relationships of each polled service as an
// installer would, one per system its drivers' polls report (#3633), named by
// the system's name, the id the simulator's world gives it, of the type
// its driver provides on that record (a booking schedules its systems;
// anything else manages what it reports on). A record the service's driver
// matches is linked by seedPlatformLinks instead. The service's own endpoints
// are the ordinary polled ones. It returns how many services it seeded.
func seedPlanServices(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, sysIDs map[string]string) (int, error) {
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	for _, sr := range rows.Services {
		c := rows.Components[sr.Comp]
		sp, err := productDriverSpec(c.Product)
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
			return 0, fmt.Errorf("devseed: service %s: driver of %s has no poll reading records by an identity", c.Key, c.Product)
		}
		matched := sp.MatchRecordKeys()
		for _, key := range keys {
			if slices.Contains(matched, key) {
				continue
			}
			relType := recordTypeOf(sp, key)
			for _, sys := range sr.Systems {
				id, ok := sysIDs[sys]
				if !ok {
					return 0, fmt.Errorf("devseed: service %s covers system %q, which the plan does not seed", c.Key, sys)
				}
				if err := seedRecord(ctx, gw, actorID, relType, compIDs[sr.Comp], key, sys, relationship.KindSystem, id, sc); err != nil {
					return 0, fmt.Errorf("devseed: relate the system of %s %s=%s: %w", c.Key, key, sys, err)
				}
			}
		}
	}
	return len(rows.Services), nil
}

// productDriverSpec is the spec of the driver that reads a product, an error
// for a product with none.
func productDriverSpec(product string) (*driver.Spec, error) {
	for _, p := range fleetProducts() {
		if p.Name == product {
			return fleetDriverSpec(p.Driver)
		}
	}
	return nil, fmt.Errorf("no product %s", product)
}

// seedPlatformLinks makes the links a person would approve on each service whose
// driver matches its records (#3889): a match only proposes, and a lab comes up
// linked with nobody clicking. The world gives each component's id on the
// platform, so the seed knows which record is which before any is heard. It
// leaves the system with the mistyped serial number to the match, so its records
// wait in Approvals for a learner to approve. A component or service an earlier
// seed made keeps the links it has, so one a person ended stays ended.
//
// polled is whether the lab has the endpoints the platform is read through. With
// none a component's link would only read as never reported, so none is made. A
// system's is, since the seed says the platform lists it.
func seedPlatformLinks(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, created []bool, sysIDs map[string]string, polled bool) error {
	all := scope.Set{All: true}
	sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	waiting := ""
	if m, ok := mistypedSerial(rows, silentProducts()); ok {
		waiting = rows.Components[m.Of].System
	}
	managed := map[string][]int{}
	for i, c := range rows.Components {
		if c.System != "" && c.System != waiting && scenario.PlatformManages(c.Platform) {
			managed[c.System] = append(managed[c.System], i)
		}
	}
	for _, sr := range rows.Services {
		c := rows.Components[sr.Comp]
		if !matchesRecords(c.Product) {
			continue
		}
		sp, err := productDriverSpec(c.Product)
		if err != nil {
			return fmt.Errorf("devseed: service %s: %w", c.Key, err)
		}
		link := func(kind, value, id string) error {
			for _, p := range sp.Provides {
				if p.For != kind || p.RecordKey == nil || len(p.Match) == 0 {
					continue
				}
				if err := seedRecord(ctx, gw, actorID, p.Type, compIDs[sr.Comp], p.RecordKey.Key, value, kind, id, sc); err != nil {
					return fmt.Errorf("devseed: link %s of %s: %w", value, c.Key, err)
				}
			}
			return nil
		}
		var lists []storage.IdentityKey
		for _, sys := range sr.Systems {
			// The platform lists a system once something in it is signed in.
			if created[sr.Comp] && len(managed[sys]) > 0 {
				if err := link(relationship.KindSystem, sys, sysIDs[sys]); err != nil {
					return err
				}
				for _, p := range sp.Provides {
					if p.For == relationship.KindSystem && p.RecordKey != nil {
						lists = append(lists, storage.IdentityKey{Key: p.RecordKey.Key, Value: sys})
					}
				}
			}
			for _, i := range managed[sys] {
				if !created[i] || !polled {
					continue
				}
				if err := link(relationship.KindComponent, scenario.DeviceID(rows.Components[i].Name), compIDs[i]); err != nil {
					return err
				}
			}
		}
		// The platform has listed these systems since before the lab opened, so its
		// slot in each is filled from the start (#3756). Else each would raise a
		// Warning that the slot is empty, and clear it at the platform's first poll.
		if _, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{compIDs[sr.Comp]: lists}); err != nil {
			return fmt.Errorf("devseed: the systems %s lists: %w", c.Key, err)
		}
	}
	return nil
}

// silentProducts says whether a product has no driver, so a component of it
// reports nothing of itself.
func silentProducts() func(product string) bool {
	silent := map[string]bool{}
	for _, p := range fleetProducts() {
		silent[p.Name] = p.Driver == ""
	}
	return func(product string) bool { return silent[product] }
}

// matchesRecords says whether a product's driver matches the records it lists to
// components and systems (#3760).
func matchesRecords(product string) bool {
	sp, err := productDriverSpec(product)
	return err == nil && len(sp.MatchRecordKeys()) > 0
}

// mistyped is a serial number typed on the wrong component: the one at On holds
// the number the one at Of says of itself, each an index into planRows.Components.
type mistyped struct{ On, Of int }

// mistypedSerial picks the one wrong serial number a seeded lab holds (#3760), so
// a learner meets a record that matches two components: a component that reports
// nothing of itself holds the serial number of the scheduling panel in the same
// system, as when a person reads the wrong label. The panel's system has another
// component the platform manages, so the system itself can still match. False for a
// plan with no such pair. Pure: silent says a product has no driver.
func mistypedSerial(rows planRows, silent func(product string) bool) (mistyped, bool) {
	managed, on := map[string]int{}, map[string]int{}
	for i, c := range rows.Components {
		if c.System == "" {
			continue
		}
		if scenario.PlatformManages(c.Platform) {
			managed[c.System]++
		}
		if _, ok := on[c.System]; !ok && silent(c.Product) {
			on[c.System] = i
		}
	}
	for i, c := range rows.Components {
		if at, ok := on[c.System]; ok && c.Platform == "scheduling-panel" && managed[c.System] > 1 {
			return mistyped{On: at, Of: i}, true
		}
	}
	return mistyped{}, false
}

// seedMistypedSerial types it, once: on a component an earlier seed made it is
// the operator's to keep, clear or correct.
func seedMistypedSerial(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, compIDs []string, created []bool) error {
	m, ok := mistypedSerial(rows, silentProducts())
	if !ok || !created[m.On] {
		return nil
	}
	value, err := json.Marshal(fleet.Serial(scenario.DeviceID(rows.Components[m.Of].Name)))
	if err != nil {
		return err
	}
	all := scope.Set{All: true}
	if _, err := gw.SetProperty(ctx, actorID, relationship.KindComponent, compIDs[m.On], "serial-number", "", value, all, all); err != nil {
		return fmt.Errorf("devseed: type a serial number on %s: %w", rows.Components[m.On].Key, err)
	}
	return nil
}

// recordTypeOf is the relationship type a driver provides on records keyed by
// this key: schedules for a booking service, manages for anything else, and
// manages when the driver names none.
func recordTypeOf(sp *driver.Spec, key string) string {
	for _, p := range sp.Provides {
		if p.RecordKey != nil && p.RecordKey.Key == key {
			return p.Type
		}
	}
	return relationship.TypeManages
}

// seedRecord makes the relationship of the type given by which a component's
// record (key=value) lands on the system or component it describes. The
// downstream is named by its uuid, since a name is unique only within a
// location. The seed made it (by: seed), so it writes no audit row. A re-seed
// finds the record already placed and keeps it, whatever it points to now.
func seedRecord(ctx context.Context, gw storage.Gateway, actorID, relType, upstream, key, value, downstreamKind, downstreamID string, sc storage.RelationshipScopes) error {
	_, err := gw.CreateRelationship(ctx, actorID, storage.RelationshipSpec{
		Type: relType, UpstreamKind: relationship.KindComponent, Upstream: upstream,
		DownstreamKind: downstreamKind, Downstream: downstreamID, Key: key, Value: value, By: relationship.BySeed,
	}, sc)
	if errors.Is(err, storage.ErrRelationshipRecordTaken) {
		return nil
	}
	return err
}
