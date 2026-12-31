package devseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/component/gantrypoe"
)

// A resolved scenario plan (internal/lab/scenario) seeds as configuration rows:
// the sites, buildings, floors and rooms, the systems in the rooms, the
// components staffing each system's slots, and the simulated endpoints on the
// components. SeedPlan is the one entry point: it drives the Gateway's Create*
// methods one row per transaction, the path every other seed takes, so names,
// labels, audit rows and derived health come out as they do for an operator's
// own writes. Metric history and telemetry are not seeded, only configuration
// (#1555).

// PlanOptions tunes a SeedPlan.
type PlanOptions struct {
	// Endpoints plans the simulated fleet: a loopback address and the
	// endpoints for every component whose product the simulator serves.
	Endpoints bool
	// Outpost, when set, places the endpoints on that outpost (which must exist).
	Outpost string
	// OutpostFor, when set, places each site's endpoints on the outpost it names
	// for that site (a plan site's name), and takes precedence over Outpost. A
	// site it names "" for falls back to Outpost. Each outpost must exist.
	OutpostFor func(site string) string
	// Unpinned makes the endpoints carry no outpost of their own: Outpost and
	// OutpostFor still name each site's outpost (for the scene's self-logs), but
	// no endpoint is pinned to it. The caller binds each site's location to its
	// outpost instead (#3514), so a later binding change moves the endpoints.
	Unpinned bool
	// PortOffset is the simulator's lift for ports below 1024 (see Options).
	PortOffset int
	// InduceUnregistered makes one simulated device answer a property key no
	// catalog registers (#1698), so its samples are refused: off by default,
	// and only with Endpoints. See InduceSpec.
	InduceUnregistered bool
	// Scene names a scene to seed beside the plan (#2932, ADR-2863), content
	// layered onto the scenario's world: the training scene's people,
	// configuration, rules, faults, method zoo and worked telemetry. A
	// learner's lab asks for it; a perf or scale lab seeds the plan bare, so
	// its figures measure the fleet and not a planted fault. With Endpoints a
	// fault is the simulator's impairment, without them the reading an outpost
	// would have landed. Empty is none.
	Scene string
	// AsOf is the day the refresh wave's dates count back from (#3052): a
	// component's install date is its room's age before it. Zero is now.
	AsOf time.Time
}

// PlanPhase is the time one stage of a seed took.
type PlanPhase struct {
	Name string
	Took time.Duration
}

// PlanResult is what a SeedPlan wrote and where the time went.
type PlanResult struct {
	Locations, Systems, Components, Slots, Endpoints int
	// Pushers is the services seeded that push their own data (#1743,
	// #3633): one component each, with a user granted the pusher role on that
	// component alone, holding no token.
	Pushers int
	// Senders is the webhook senders seeded (#1747): one component each,
	// counted in Components, with one webhook endpoint (not counted in
	// Endpoints, which is the simulated fleet's), its own signing secret and
	// a relationship per system it speaks for.
	Senders int
	// Services is the polled services seeded (#2765), each with a relationship per system it covers.
	Services int
	Phases   []PlanPhase
	// Induced is the device InduceUnregistered attached, nil when off.
	Induced *Induced
	// SceneSkipped names each scene item the plan does not place (Scene.Skipped).
	SceneSkipped []string
}

// locationRow is one location of a plan; Parent is the key of another, empty
// for a site.
type locationRow struct{ Key, Name, Label, Type, Parent string }

// systemRow is one system of a plan, placed in the room Room (a location key).
type systemRow struct{ Key, Name, Label, Standard, SystemType, Room string }

// componentRow is one component of a plan: a product placed in a room of Site,
// filling Slot of System. Its Name is the plan's own (the world's, #2773):
// the seed onboards the component under exactly that name. A webhook
// sender's component (#1747) is placed at its site and fills no slot; with an
// empty Room it is at no location (#3760), and Site still says whose outpost
// runs it.
type componentRow struct {
	Key, Name, Product, Site, Room, System, Slot string
	// Control wires the device's control face too (scenario.SlotFill.Control).
	Control bool
	// Platform is the kind a meeting platform lists the component as, "" when
	// it lists none (scenario.SlotFill.Platform, #2790).
	Platform string
	// Label is the label the component is created with ("" lets the platform
	// make it): a polled service's, from its manifest entry (#2757).
	Label string
	// SlotLabel is the label of the standard's slot the component fills (#3192),
	// "" for a component filling no slot, a member, or a slot the standard does
	// not label. A placed component reads by it, not by its type's label.
	SlotLabel string
	// Ordinal is the component's place among a slot of several (1-based), 0
	// for a slot of one. A name the world gave carries no number the platform
	// owns, so the seed puts the ordinal in the label itself (#2757).
	Ordinal int
	// Member is a component of System's room filling no slot (scenario
	// SlotFill.Member, #2932): the seed makes it a member of the system.
	Member bool
	// Lifecycle is its room's place in the refresh wave (#3052), nil for a
	// scenario that declares none and for a sender or a service.
	Lifecycle *scenario.SystemLifecycle
}

// label is the label the seed creates the component with, "" to let the
// platform make it: the manifest's for a service, else the label of the slot it
// fills (#3192, a component reads by what it is in its room), else the component
// type's label; the slot ordinal follows when the slot holds several, as the
// platform's own rule reads for a name it minted (#2757). typeLabels is the label
// of each product's component type. A component filling no slot and holding no
// ordinal returns "": the platform labels it by its type.
func (c componentRow) label(typeLabels map[string]string) string {
	if c.Label != "" {
		return c.Label
	}
	base := c.SlotLabel
	if base == "" {
		base = typeLabels[c.Product]
	}
	if c.Ordinal > 0 && base != "" {
		return fmt.Sprintf("%s %d", base, c.Ordinal)
	}
	return c.SlotLabel
}

// relabel is the label a component a seed made before (#3192) takes on a
// re-seed, and whether it takes one: the plan's, when the component still reads
// as the seed once labelled it (the component type's label, numbered by the slot
// ordinal), so an operator's own rename is never overwritten. have is its
// current label.
func (c componentRow) relabel(typeLabels map[string]string, have string) (string, bool) {
	want := c.label(typeLabels)
	if c.Label != "" || c.SlotLabel == "" || want == "" || have == want {
		return "", false
	}
	before := typeLabels[c.Product]
	if c.Ordinal > 0 && before != "" {
		before = fmt.Sprintf("%s %d", before, c.Ordinal)
	}
	if have != before {
		return "", false
	}
	return want, true
}

// slotLabelsOf is the label of each slot of the shipped standard name, by slot
// name, a variant's own slots over those of the standards it hangs off (#3192).
// Pure: the shipped template catalog is the only input.
func slotLabelsOf(name string) map[string]string {
	cat := labcatalog.Templates()
	out := map[string]string{}
	for i := 0; name != "" && i < 32; i++ {
		t, err := cat.GetKind(name, template.KindStandard)
		if err != nil || t.Standard == nil {
			break
		}
		for _, sl := range t.Standard.Slots {
			if _, ok := out[sl.Name]; !ok && sl.Label != "" {
				out[sl.Name] = sl.Label
			}
		}
		name = t.Standard.Parent
	}
	return out
}

// componentTypeLabelsByProduct is the label of the component type each fleet
// product is classified under.
func componentTypeLabelsByProduct() map[string]string {
	types := seed.ShippedComponentTypeLabels()
	out := map[string]string{}
	for _, p := range fleetProducts() {
		out[p.Name] = types[p.ComponentType]
	}
	return out
}

// planRows is a plan flattened to the rows a seed creates, in creation order.
// Creation order is part of the contract: a platform-minted name is the stem
// plus the lowest free ordinal in its placement, so the same plan always mints
// the same names.
type planRows struct {
	Locations  []locationRow
	Systems    []systemRow
	Components []componentRow
	Senders    []senderRow
	// Pushers are the services that send their own data (#3633).
	Pushers []pusherRow
	// Services are the polled services (#2765): components with no slot and no webhook.
	Services []serviceRow
	// Connections are the power cords the plan's feeds declare (#2915)
	// and its switches' network links (#3807), each end an index into Components.
	Connections []connectionRow
}

// connectionRow is one connection of a plan, both ends an index into
// planRows.Components: a power cord, where the component at Comp is fed by the
// outlet Port of the one at Upstream, or a network link (#3807), where it is
// plugged into Port of the switch at Upstream.
type connectionRow struct {
	Comp, Upstream int
	Kind           string
	Port           string
}

// networkLinks are the network links of a plan's switches (#3807): for each
// switch of the Gantry line, a link from each port to the component the
// simulator plugs into it. The rule is the simulator's own (gantrypoe.Wiring),
// and so is the lookup: the peer of a port is the component of the wired
// product in the switch's own room, the last such when a room holds two, as the
// simulator finds it. A port whose product the room lacks has no link. Pure.
func networkLinks(comps []componentRow) []connectionRow {
	type place struct{ site, room string }
	last := map[place]map[string]int{} // the last component of each product, by room
	for i, c := range comps {
		if c.Room == "" {
			continue
		}
		k := place{c.Site, c.Room}
		if last[k] == nil {
			last[k] = map[string]int{}
		}
		last[k][c.Product] = i
	}
	var out []connectionRow
	for i, c := range comps {
		wires, ok := gantrypoe.Wiring(c.Product)
		if !ok || c.Room == "" {
			continue
		}
		for _, w := range wires {
			if peer, found := last[place{c.Site, c.Room}][w.Product]; found && peer != i {
				out = append(out, connectionRow{Comp: peer, Upstream: i, Kind: connection.KindNetworkLink, Port: w.Port})
			}
		}
	}
	return out
}

// pusherComponents is how many components are a sender or a service rather
// than a slot's: one that is both counts once.
func (r planRows) pusherComponents() int {
	seen := map[int]bool{}
	for _, s := range r.Senders {
		seen[s.Comp] = true
	}
	for _, s := range r.Services {
		seen[s.Comp] = true
	}
	for _, s := range r.Pushers {
		seen[s.Comp] = true
	}
	return len(seen)
}

// members is how many components are a system's member filling no slot.
func (r planRows) members() int {
	n := 0
	for _, c := range r.Components {
		if c.Member {
			n++
		}
	}
	return n
}

// rowsOf flattens a plan with every service it declares. Pure.
func rowsOf(p *scenario.Plan) planRows { return planRowsOf(p, true) }

// planRowsOf flattens a plan. Pure. sending false leaves out the services that
// only push: with no outpost no simulator runs, so nothing would ever push for
// them and each would raise its not-heard alarm for a fault nobody planted. Every place takes the label the site calls it
// by, generated from the plan (#2934); its name stays the address.
func planRowsOf(p *scenario.Plan, sending bool) planRows {
	var r planRows
	seen := map[string]bool{}
	add := func(l locationRow) {
		if !seen[l.Key] {
			seen[l.Key] = true
			r.Locations = append(r.Locations, l)
		}
	}
	for _, site := range p.Sites {
		add(locationRow{Key: site.Name, Name: site.Name, Label: site.Label, Type: "campus"})
		for _, b := range site.Buildings {
			add(locationRow{Key: b.Name, Name: b.Name, Label: b.Label, Type: "building", Parent: site.Name})
			for f := 1; f <= b.Floors; f++ {
				fl := fmt.Sprintf("%s-%d", b.Name, f)
				add(locationRow{Key: fl, Name: fl, Label: scenario.FloorLabel(f), Type: "floor", Parent: b.Name})
			}
		}
		for _, s := range site.Systems {
			slotLabels := slotLabelsOf(s.Standard)
			first := map[string]int{} // the index of each slot's first component
			// A room reads as its company names it (#2934): the label of the
			// system it holds, the first the plan places there when it holds two.
			add(locationRow{Key: s.Room, Name: s.Room, Label: s.Label, Type: "room", Parent: s.Floor})
			r.Systems = append(r.Systems, systemRow{
				Key: s.Name, Name: s.Name, Label: s.Label, Standard: s.Standard, SystemType: s.SystemType, Room: s.Room,
			})
			for _, fill := range s.Slots {
				for n := 1; n <= fill.Count; n++ {
					ordinal := 0
					if fill.Count > 1 {
						ordinal = n
					}
					r.Components = append(r.Components, componentRow{Ordinal: ordinal,
						Key: fmt.Sprintf("%s/%s/%d", s.Name, fill.Slot, n), Name: scenario.ComponentName(s.Name, fill.Slot, n), Product: fill.Product,
						Site: site.Name, Room: s.Room, System: s.Name, Slot: fill.Slot, Control: fill.Control, Platform: fill.Platform,
						Member: fill.Member, Lifecycle: s.Lifecycle,
					})
					if !fill.Member {
						r.Components[len(r.Components)-1].SlotLabel = slotLabels[fill.Slot]
					}
					if n == 1 {
						first[fill.Slot] = len(r.Components) - 1
					}
				}
			}
			// A feed powers every component of its slots from the first
			// component of its source's slot (scenario.Feed).
			for _, fill := range s.Slots {
				for _, feed := range fill.PoweredBy {
					up, ok := first[feed.Slot]
					if !ok {
						continue
					}
					for n := 0; n < fill.Count; n++ {
						r.Connections = append(r.Connections, connectionRow{Comp: first[fill.Slot] + n, Upstream: up, Kind: connection.KindPowerCord, Port: feed.Outlet})
					}
				}
			}
		}
		for _, ps := range site.Pushers {
			if !ps.HasAddress() && !sending {
				continue
			}
			// A service that matches its records matches at its location and
			// below (#3760), so one account for every site is at no location.
			at := site.Name
			if matchesRecords(ps.Profile) {
				at = ""
			}
			r.Components = append(r.Components, componentRow{Key: ps.Name, Name: ps.Name, Label: ps.Label, Product: ps.Profile, Site: site.Name, Room: at})
			comp := len(r.Components) - 1
			if ps.Webhook {
				r.Senders = append(r.Senders, senderRow{Comp: comp, Systems: ps.Systems, Service: ps.Service})
			}
			if ps.Pushes {
				r.Pushers = append(r.Pushers, pusherRow{Comp: comp, Systems: ps.Systems})
			}
			if ps.Service {
				r.Services = append(r.Services, serviceRow{Comp: comp, Systems: ps.Systems})
			}
		}
	}
	r.Connections = append(r.Connections, networkLinks(r.Components)...)
	return r
}

// planRun times the stages of a seed.
type planRun struct {
	res  *PlanResult
	last time.Time
}

func (r *planRun) done(name string) {
	now := time.Now()
	r.res.Phases = append(r.res.Phases, PlanPhase{Name: name, Took: now.Sub(r.last)})
	r.last = now
}

// SeedPlan seeds a resolved plan as configuration rows. actorID is the audit
// actor (empty for a system actor). It returns the counts written and the time
// each stage took.
func SeedPlan(ctx context.Context, gw storage.Gateway, actorID string, p *scenario.Plan, opts PlanOptions) (PlanResult, error) {
	var res PlanResult
	run := &planRun{res: &res, last: time.Now()}
	// The lab's catalog before anything names it: its vendors, drivers and
	// products are the lab's own rows, not the boot seed's (ADR-3250).
	if err := labcatalog.Seed(ctx, gw, actorID); err != nil {
		return res, fmt.Errorf("devseed: seed the lab catalog: %w", err)
	}
	run.done("catalog")
	if _, err := template.CreateAllStandards(ctx, gw, labcatalog.Templates(), actorID); err != nil {
		return res, fmt.Errorf("devseed: create the standards from their templates: %w", err)
	}
	run.done("standards")
	rows := planRowsOf(p, opts.Endpoints)
	senders, err := shippedSenders(rows)
	if err != nil {
		return res, err
	}
	locIDs, sysIDs, compIDs, created, err := seedRows(ctx, gw, actorID, rows, run) // compIDs by creation order, parallel to rows.Components
	if err != nil {
		return res, err
	}
	if opts.Unpinned && opts.Endpoints {
		if err := bindSiteOutposts(ctx, gw, actorID, p, opts); err != nil {
			return res, err
		}
	}
	asOf := opts.AsOf
	if asOf.IsZero() {
		asOf = time.Now()
	}
	if err := seedLifecycle(ctx, gw, actorID, p, rows, compIDs, created, asOf); err != nil {
		return res, err
	}
	run.done("lifecycle")
	res.Locations, res.Systems, res.Components, res.Slots = len(rows.Locations), len(rows.Systems), len(rows.Components), len(rows.Components)-rows.pusherComponents()-rows.members()
	n, err := seedPlanPushers(ctx, gw, actorID, rows, compIDs, sysIDs)
	if err != nil {
		return res, err
	}
	res.Pushers = n
	run.done("pushers")
	if res.Senders, err = seedPlanSenders(ctx, gw, actorID, senders, compIDs, sysIDs); err != nil {
		return res, err
	}
	run.done("senders")
	if res.Services, err = seedPlanServices(ctx, gw, actorID, rows, compIDs, sysIDs); err != nil {
		return res, err
	}
	if err := seedMistypedSerial(ctx, gw, actorID, rows, compIDs, created); err != nil {
		return res, err
	}
	if err := seedPlatformLinks(ctx, gw, actorID, rows, compIDs, created, sysIDs, opts.Endpoints); err != nil {
		return res, err
	}
	run.done("services")
	// The scene's names are the plan's: each component by its world name.
	byName := make(map[string]string, len(compIDs))
	rowOf := make(map[string]componentRow, len(compIDs))
	for i, c := range rows.Components {
		byName[c.Name] = compIDs[i]
		rowOf[compIDs[i]] = c
	}
	var scene Scene
	if opts.Scene != "" {
		if scene, err = ShippedScene(opts.Scene, p); err != nil {
			return res, err
		}
		res.SceneSkipped = scene.Skipped
		// The scene's faults are set once, on the seed that first lays the scene
		// down (sceneLaidDown), before the rest of the scene: a lab kept without
		// its scene and run again with it gets them, and a presenter who lifts one
		// finds it still lifted after a re-run.
		if opts.Endpoints {
			if laid, err := sceneLaidDown(ctx, gw, scene.Doc); err != nil {
				return res, err
			} else if !laid {
				faults, err := scene.impairments(byName)
				if err != nil {
					return res, err
				}
				for id, imp := range faults {
					if _, err := gw.SetSimImpairment(ctx, actorID, id, imp); err != nil {
						return res, fmt.Errorf("devseed: impair %s: %w", id, err)
					}
				}
			}
		}
		if err := seedSceneConfig(ctx, gw, actorID, scene, locIDs, byName); err != nil {
			return res, err
		}
		run.done("scene")
	}
	if opts.Endpoints {
		n, induced, err := seedPlanEndpoints(ctx, gw, actorID, rows, compIDs, opts, run)
		if err != nil {
			return res, err
		}
		res.Endpoints, res.Induced = n, induced
	} else if opts.InduceUnregistered {
		return res, fmt.Errorf("devseed: an induced refusal needs the simulated fleet's endpoints")
	}
	if opts.Scene == "" {
		return res, nil
	}
	outpostOf := func(compID string) *string { return opts.pinOf(rowOf[compID]) }
	hq := "" // the outpost whose self-logs the scene lands: its telemetry's site's
	if site := scene.Telemetry.OutpostLogs; site != "" {
		if o := opts.outpostOf(site); o != nil {
			hq = *o
		}
	}
	if opts.Endpoints {
		// The method zoo and the planted faults, then the secret copies planted
		// below the platform, after every endpoint (an attach takes the nearest
		// secret of a name, and these endpoints want the platform's, #820).
		if err := seedSimEndpoints(ctx, gw, actorID, scene.Doc, locIDs, byName, opts.PortOffset, outpostOf); err != nil {
			return res, err
		}
		if err := seedSimSecrets(ctx, gw, actorID, scene.Doc, locIDs, byName, true); err != nil {
			return res, err
		}
	} else {
		if err := seedFaultReadings(ctx, gw, scene.Doc, byName); err != nil {
			return res, err
		}
		if err := seedMemberSeries(ctx, gw, scene.Telemetry.MemberSeries, byName); err != nil {
			return res, err
		}
		hq = "" // no outpost runs, so none narrates itself
	}
	if err := seedSceneRules(ctx, gw, actorID, scene); err != nil {
		return res, err
	}
	if err := seedSceneTelemetry(ctx, gw, actorID, scene, byName, sysIDs, hq); err != nil {
		return res, err
	}
	run.done("scene endpoints and telemetry")
	return res, nil
}

// seedLifecycle dates the plan's fleet (#3052, ADR-3052). Each product's
// manufacturer end of support and end of life, fixed dates, are set once on the
// product, and every component of it inherits them: set on every seed, as a
// contract line is, so the product reads the manifest's dates. Each component
// takes its room's install-date, counted back from asOf, and its warranty-end,
// its product's term after that install. A component this seed created is
// dated; one an earlier seed made is dated only when it holds no install-date
// (that seed stopped before it got there), so a kept lab's fleet keeps the
// dates it was given and ages as the days pass, and an operator's correction
// stands.
func seedLifecycle(ctx context.Context, gw storage.Gateway, actorID string, p *scenario.Plan, rows planRows, compIDs []string, created []bool, asOf time.Time) error {
	all := scope.Set{All: true}
	for _, pl := range p.Products {
		for _, d := range [...]struct{ name, date string }{{"end-of-support", pl.EndOfSupport}, {"end-of-life", pl.EndOfLife}} {
			if d.date == "" {
				continue
			}
			if err := gw.UpsertProductProperty(ctx, pl.Product.Name, storage.ProductPropertySpec{
				PropertyTypeName: d.name, DefaultValue: json.RawMessage(`"` + d.date + `"`),
			}); err != nil {
				return fmt.Errorf("devseed: set %s's %s: %w", pl.Product.Name, d.name, err)
			}
		}
	}
	for i, c := range rows.Components {
		if c.Lifecycle == nil {
			continue
		}
		if !created[i] {
			dated, err := hasProperty(ctx, gw, compIDs[i], "install-date")
			if err != nil {
				return fmt.Errorf("devseed: read %s's lifecycle: %w", c.Key, err)
			}
			if dated {
				continue
			}
		}
		installed := c.Lifecycle.Installed(asOf)
		dates := []struct{ name, date string }{{"install-date", scenario.LifecycleDate(installed)}}
		if pl, ok := p.ProductLife(c.Product); ok {
			dates = append(dates, struct{ name, date string }{"warranty-end", pl.WarrantyEnd(installed)})
		}
		for _, pv := range dates {
			if _, err := gw.SetProperty(ctx, actorID, "component", compIDs[i], pv.name, "", json.RawMessage(`"`+pv.date+`"`), all, all); err != nil {
				return fmt.Errorf("devseed: date %s's %s: %w", c.Key, pv.name, err)
			}
		}
	}
	return nil
}

// hasProperty says whether the component holds a value of the property set
// on it.
func hasProperty(ctx context.Context, gw storage.Gateway, compID, name string) (bool, error) {
	props, err := gw.EffectiveProperties(ctx, "component", compID, scope.Set{All: true})
	if err != nil {
		return false, err
	}
	for _, p := range props {
		if p.PropertyTypeName == name && p.IsSet {
			return true, nil
		}
	}
	return false, nil
}

// seedRows creates the plan's rows through the Gateway's Create methods, one
// transaction each, and returns the system ids by key, the component ids in
// creation order and which of those components this seed created.
func seedRows(ctx context.Context, gw storage.Gateway, actorID string, rows planRows, run *planRun) (map[string]string, map[string]string, []string, []bool, error) {
	all := scope.Set{All: true}
	locIDs := make(map[string]string, len(rows.Locations))
	// Every row is looked up by its plan name before it is created (#2932):
	// the world names each one uniquely, so a row of that name is the one an
	// earlier seed of this plan made, and a re-run reconciles what exists
	// rather than failing on it.
	for _, l := range rows.Locations {
		if have, err := gw.GetLocation(ctx, l.Name, all); err == nil {
			locIDs[l.Key] = have.ID
			continue
		} else if !errors.Is(err, storage.ErrLocationNotFound) {
			return nil, nil, nil, nil, fmt.Errorf("devseed: look up location %q: %w", l.Key, err)
		}
		spec := storage.LocationSpec{Name: l.Name, Label: l.Label, LocationType: l.Type}
		if l.Parent != "" {
			pid := locIDs[l.Parent]
			spec.ParentName = &pid
		}
		created, err := gw.CreateLocation(ctx, actorID, spec, all, all)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("devseed: create location %q: %w", l.Key, err)
		}
		locIDs[l.Key] = created.ID
	}
	run.done("locations")
	sysIDs := make(map[string]string, len(rows.Systems))
	for _, s := range rows.Systems {
		have, err := lookUpPlannedSystem(ctx, gw, s.Name, locIDs[s.Room])
		if err == nil {
			sysIDs[s.Key] = have.ID
			continue
		} else if !errors.Is(err, storage.ErrSystemNotFound) {
			return nil, nil, nil, nil, fmt.Errorf("devseed: look up system %q: %w", s.Key, err)
		}
		std, st, loc := s.Standard, s.SystemType, locIDs[s.Room]
		created, err := gw.CreateSystem(ctx, actorID, storage.SystemSpec{
			Name: s.Name, Label: s.Label, StandardID: &std, SystemTypeID: &st, LocationName: &loc,
		}, all, all, all)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("devseed: create system %q: %w", s.Key, err)
		}
		sysIDs[s.Key] = created.ID
	}
	run.done("systems")
	compIDs := make([]string, 0, len(rows.Components))
	created := make([]bool, 0, len(rows.Components))
	typeLabels := componentTypeLabelsByProduct()
	for _, c := range rows.Components {
		if have, err := gw.GetComponent(ctx, c.Name, all); err == nil {
			if label, ok := c.relabel(typeLabels, have.Label); ok {
				if _, err := gw.UpdateComponent(ctx, actorID, c.Name, storage.ComponentPatch{Label: &label}, all, all); err != nil {
					return nil, nil, nil, nil, fmt.Errorf("devseed: relabel component %q: %w", c.Key, err)
				}
			}
			compIDs = append(compIDs, have.ID)
			created = append(created, false)
			continue
		} else if !errors.Is(err, storage.ErrComponentNotFound) {
			return nil, nil, nil, nil, fmt.Errorf("devseed: look up component %q: %w", c.Key, err)
		}
		prod := c.Product
		var at *string
		if loc := locIDs[c.Room]; c.Room != "" {
			at = &loc
		}
		made, err := gw.CreateComponent(ctx, actorID, storage.ComponentSpec{Name: c.Name, Label: c.label(typeLabels), ProductName: &prod, LocationName: at,
			Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}}, all, all, all, all, all)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("devseed: create component %q: %w", c.Key, err)
		}
		compIDs = append(compIDs, made.ID)
		created = append(created, true)
	}
	run.done("components")
	// What an earlier seed staffed is left alone (#2932): staffing makes the
	// component a member in the same write, so a member is a staffed one.
	members := map[string]map[string]bool{}
	routes := displayRoutes(rows.Components)
	for i, c := range rows.Components {
		if c.Slot == "" {
			continue // a sender fills no slot
		}
		sys := sysIDs[c.System]
		if members[sys] == nil {
			ms, err := gw.ListMembers(ctx, sys, all, all)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("devseed: read the members of %q: %w", c.System, err)
			}
			members[sys] = map[string]bool{}
			for _, m := range ms {
				members[sys][m.ComponentUUID] = true
			}
		}
		if members[sys][compIDs[i]] {
			continue
		}
		if c.Member {
			// A member fills no slot (#2932); AddMember is idempotent.
			if err := gw.AddMember(ctx, actorID, sysIDs[c.System], compIDs[i], all, all, all, all); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("devseed: make %s a member of %q: %w", c.Key, c.System, err)
			}
			continue
		}
		opts := storage.AssignOptions{Connections: storage.ConnectionScopes{ComponentUpdate: all, ComponentCommand: all}}
		if r, ok := routes[i]; ok {
			opts.RouteInstance = &r
		}
		if err := gw.AssignSlotWith(ctx, actorID, sysIDs[c.System], c.Slot, compIDs[i], opts, all, all, all, all); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("devseed: staff %s of %q: %w", c.Slot, c.System, err)
		}
	}
	run.done("slots")
	scopes := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
	for _, d := range rows.Connections {
		spec := storage.RelationshipSpec{Type: relationship.TypeConnection, Kind: d.Kind, UpstreamInstance: d.Port, By: relationship.BySeed,
			Upstream: compIDs[d.Upstream], DownstreamKind: relationship.KindComponent, Downstream: compIDs[d.Comp]}
		if _, err := gw.CreateRelationship(ctx, actorID, spec, scopes); err != nil && !errors.Is(err, storage.ErrConnectionExists) {
			return nil, nil, nil, nil, fmt.Errorf("devseed: %s of %s to %s (port %q): %w", d.Kind, rows.Components[d.Comp].Key, rows.Components[d.Upstream].Key, d.Port, err)
		}
	}
	run.done("connections")
	if err := seedRoomRules(ctx, gw, actorID); err != nil {
		return nil, nil, nil, nil, err
	}
	run.done("rules")
	return locIDs, sysIDs, compIDs, created, nil
}

// RoomRules are the calc rules that carry a member's reading up to its room
// (#2757): a standard declares a metric on the system, a device reports it on
// its component, and a rule reads it from every member the system's slots hold
// and writes one value as the room's own. Seeded with the plan, as the plan's
// components are, bound to every standard declaring slots (#3256), and inert
// in a room with no such member.
// It is a function, not a shared value: creating a rule writes the resolved
// key ids back into its inputs, which would carry one database's ids to the next.
func RoomRules() []storage.CalcRuleSpec {
	return []storage.CalcRuleSpec{
		{
			Name: "room-occupancy", Label: "Room occupancy",
			Description: "A room's occupancy-count is the most people any of its people counters reports.",
			OwnerKind:   "system",
			Inputs:      []rules.CalcInput{{Alias: "c", Key: "people-count"}},
			Reduce:      rules.CalcReduce{Expr: "max(c)"},
			OutputKey:   "occupancy-count",
		},
		{
			Name: "room-temperature", Label: "Room temperature",
			Description: "A room's room-temperature is the average of what its members read, the control processor's sensor being the lab's.",
			OwnerKind:   "system",
			Inputs:      []rules.CalcInput{{Alias: "c", Key: "room-sensor-temperature"}},
			Reduce:      rules.CalcReduce{Expr: "avg(c)"},
			OutputKey:   "room-temperature",
		},
	}
}

// seedRoomRules seeds each of RoomRules once; a plan seeded again finds them
// and leaves them as they are.
func seedRoomRules(ctx context.Context, gw storage.Gateway, actorID string) error {
	for _, spec := range RoomRules() {
		if _, err := gw.GetCalcRule(ctx, spec.OwnerKind, spec.Name); err == nil {
			continue
		} else if !errors.Is(err, storage.ErrCalcRuleNotFound) {
			return fmt.Errorf("devseed: look up calc rule %q: %w", spec.Name, err)
		}
		spec.ComponentRead = scope.Set{All: true}
		if _, err := gw.CreateCalcRule(ctx, actorID, spec, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrCalcRuleExists) {
			return fmt.Errorf("devseed: create calc rule %q: %w", spec.Name, err)
		}
		if err := bindCalcRuleWhereItFits(ctx, gw, actorID, spec.OwnerKind, spec.Name); err != nil {
			return fmt.Errorf("devseed: bind calc rule %q: %w", spec.Name, err)
		}
	}
	return nil
}

// sceneLaidDown reports whether an earlier seed laid the scene down: its first
// event rule exists, or, for a scene with none (its rules are official,
// #3175), its first subscription. A scene with neither reads as never laid
// down, so its faults are set on every seed.
func sceneLaidDown(ctx context.Context, gw storage.Gateway, doc Doc) (bool, error) {
	if len(doc.EventRules) > 0 {
		_, err := gw.GetEventRule(ctx, doc.EventRules[0].Name, scope.Set{All: true})
		if errors.Is(err, storage.ErrEventRuleNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("devseed: look up the scene's event rule: %w", err)
		}
		return true, nil
	}
	if len(doc.Subscriptions) == 0 {
		return false, nil
	}
	s := doc.Subscriptions[0]
	owner, err := gw.ResolveUsername(ctx, s.User)
	if errors.Is(err, storage.ErrUserNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("devseed: look up the scene's subscription owner: %w", err)
	}
	_, err = gw.GetPersonalRule(ctx, owner, s.Name)
	if errors.Is(err, storage.ErrActionRuleNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("devseed: look up the scene's subscription: %w", err)
	}
	return true, nil
}

// routedSlots are the display and projector slots a room's control processor
// feeds, in the order its outputs are numbered (#3213): the room's main
// picture first, a confidence monitor after it.
var routedSlots = []string{"projection", "main-display", "class-display", "front-display", "confidence-display"}

// displayRoutes numbers each system's display and projector members by the
// processor output feeding them, out1 upward in routedSlots order and then
// row order, so a standard's routing rule reads a route on every member the
// lab staffs. The control processor simulates four outputs. Pure.
func displayRoutes(comps []componentRow) map[int]string {
	type member struct{ row, rank int }
	bySystem := map[string][]member{}
	for i, c := range comps {
		if c.Slot == "" || c.Member {
			continue
		}
		rank := slices.Index(routedSlots, c.Slot)
		if rank < 0 {
			continue
		}
		bySystem[c.System] = append(bySystem[c.System], member{i, rank})
	}
	out := map[int]string{}
	for _, ms := range bySystem {
		sort.SliceStable(ms, func(a, b int) bool { return ms[a].rank < ms[b].rank })
		for n, m := range ms {
			if n < 4 {
				out[m.row] = fmt.Sprintf("out%d", n+1)
			}
		}
	}
	return out
}

// lookUpPlannedSystem finds the system an earlier seed of this plan made. A
// system's name is unique only within its location, so when an operator has
// added a system of the same name elsewhere (#3632) the bare name is
// ambiguous, and the planned one is found by its address under its own
// location instead.
func lookUpPlannedSystem(ctx context.Context, gw storage.Gateway, name, locationID string) (*storage.System, error) {
	all := scope.Set{All: true}
	have, err := gw.GetSystem(ctx, name, all)
	var amb *storage.ErrAmbiguousName
	if !errors.As(err, &amb) || locationID == "" {
		return have, err
	}
	loc, lerr := gw.GetLocation(ctx, locationID, all)
	if lerr != nil {
		return nil, fmt.Errorf("devseed: look up the location of system %q: %w", name, lerr)
	}
	return gw.GetSystem(ctx, loc.Path+".$sys."+name, all)
}
