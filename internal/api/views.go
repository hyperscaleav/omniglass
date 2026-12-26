package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The views tier: reads shaped for one operator surface rather than for one
// entity.
//
// Every other read here answers "what is this row"; a view answers "what does
// this screen need", and it exists precisely when composing the entity reads in
// the browser would be the wrong shape. The fleet renderers are the first case. It
// paints one square per component across the whole fleet, and fetching an
// fleet-sized component list to do that is a page that never finishes loading,
// so the projection carries a dot (an id, a verdict, two flags) and nothing an
// operator can only see after clicking.
//
// A view is a READ and only a read. It composes the Storage Gateway's scoped
// reads and adds no write path, no cache, and no judgement of its own: the
// verdicts it serves are the ones the health rollup already recorded, so the
// a renderer and the detail page cannot land on different answers about a room.

type fleetDotBody struct {
	Component string `json:"component" doc:"The component's uuid: what a renderer navigates to when a dot is clicked"`
	Name      string `json:"name" doc:"The component's name, for the dot's hover title"`
	Health    string `json:"health" doc:"healthy, degraded, or outage: the component's own health, which is the only thing that colours the dot"`
	Primary   bool   `json:"primary" doc:"True in the component's primary system, the one cluster that draws it solid. A shared component is a ghost outline everywhere else, so the fleet never counts one physical device twice"`
	Shared    bool   `json:"shared" doc:"True when the component belongs to more than one system, which is what earns it a ring"`
}

// fleetAboveBody is one location above a row that says where it is. One the caller
// may not read is a name-only reference (NameRef): its name, its label and no id.
type fleetAboveBody struct {
	NameRef
	ID string `json:"id,omitempty" doc:"The location's uuid, on a location the caller may read. Absent on one they may not, which is then its name and label and nothing else (ADR-3888)"`
}

type fleetComponentBody struct {
	Component         string           `json:"component" doc:"The component's uuid"`
	Location          string           `json:"location,omitempty" doc:"The uuid of the location the component is at, given only with location_inherited; absent when the caller may not read it (above then says where it is)"`
	LocationInherited bool             `json:"location_inherited,omitempty" doc:"True when the component has no location of its own, and location or above is where the nearest component above it with one is. Absent otherwise"`
	Above             []fleetAboveBody `json:"above,omitempty" doc:"Given only when the caller may not read the location: the locations above the component, outermost first and the one it sits at last, starting at the nearest one the caller may read, else at the top of the tree. One the caller may not read is its name and label alone"`
}

type fleetSystemBody struct {
	ID       string `json:"id" doc:"The system's uuid, the address a renderer navigates by"`
	Name     string `json:"name"`
	Label    string `json:"label"`
	Location string `json:"location,omitempty" doc:"The uuid of the location this system is at: its own or, when it has none, that of the nearest system above it that has one (location_inherited says so). Absent when neither has one, or when the caller may not read the location (above then says where it is)"`
	// Only the system's own missing location, which its own read already says; it
	// names no system above it.
	LocationInherited bool             `json:"location_inherited,omitempty" doc:"True when the system has no location of its own, and location or above is where the system it belongs to is. Absent otherwise"`
	Above             []fleetAboveBody `json:"above,omitempty" doc:"Given only when the caller may not read the system's location: the locations above the system, outermost first and the one it sits at last, starting at the nearest one the caller may read, else at the top of the tree. One the caller may not read is its name and label alone"`
	Health            string           `json:"health" doc:"The system's recorded health, the same one its health read serves"`
	Dots              []fleetDotBody   `json:"dots" doc:"One entry per component in this system; empty when the caller may read the system but not its components"`
}

type fleetLocationBody struct {
	ID             string           `json:"id" doc:"The location's uuid, the address a renderer navigates by"`
	Name           string           `json:"name"`
	Label          string           `json:"label"`
	LocationType   string           `json:"location_type" doc:"The type's name, which the band renders as its type chip"`
	LocationTypeID string           `json:"location_type_id" doc:"The type's uuid, the stable handle beside its renameable name"`
	Parent         string           `json:"parent,omitempty" doc:"The uuid of this location's parent; absent on a root, and where the caller may not read the parent, where above says what is over it. The tree is flat here and assembled by the client"`
	Above          []fleetAboveBody `json:"above,omitempty" doc:"Given only when the caller may not read the location's parent: the locations above this one, outermost first and its parent last, starting at the nearest one the caller may read, else at the top of the tree. One the caller may not read is its name and label alone"`
	Health         string           `json:"health" doc:"The location's recorded health, worst-wins over the systems beneath it"`
}

type fleetViewOutput struct {
	Body struct {
		Locations  []fleetLocationBody  `json:"locations" doc:"Every location the caller may read, flat: each carries its parent, and the client builds the tree. Flat rather than nested so the fleet can be gathered into bands by something other than location without a second read"`
		Systems    []fleetSystemBody    `json:"systems" doc:"Every system the caller may read, each carrying its dots"`
		Components []fleetComponentBody `json:"components,omitempty" doc:"Each component the caller may read that is in no system they may read and whose own row does not say where it is: it is at a location they may not read, or has none of its own and is where a component above it is. Absent when there is none"`
		OpenAlarms *int                 `json:"open_alarms,omitempty" doc:"How many alarms are open (not cleared) on the components the caller may read, wherever they sit; absent without a component read, never zero"`
	}
}

func toFleetAbove(above []storage.FleetAbove) []fleetAboveBody {
	if len(above) == 0 {
		return nil
	}
	out := make([]fleetAboveBody, len(above))
	for i, l := range above {
		out[i] = fleetAboveBody{NameRef: NameRef{Name: l.Name, Label: l.Label}, ID: l.ID}
	}
	return out
}

func toFleetViewOutput(v *storage.FleetView) *fleetViewOutput {
	out := &fleetViewOutput{}
	out.Body.OpenAlarms = v.OpenAlarms
	// The locations listed are exactly the ones the caller may read, so a
	// parent or a placement names one only when it is listed (#3040).
	readable := make(map[string]bool, len(v.Locations))
	for i := range v.Locations {
		readable[v.Locations[i].ID] = true
	}
	out.Body.Locations = make([]fleetLocationBody, 0, len(v.Locations))
	for i := range v.Locations {
		l := &v.Locations[i]
		body := fleetLocationBody{
			ID: l.ID, Name: l.Name, Label: l.Label,
			LocationType: l.LocationType, LocationTypeID: l.LocationTypeID, Health: l.Verdict,
			Above: toFleetAbove(l.Above),
		}
		if l.ParentID != nil && readable[*l.ParentID] {
			body.Parent = *l.ParentID
		}
		out.Body.Locations = append(out.Body.Locations, body)
	}
	out.Body.Systems = make([]fleetSystemBody, 0, len(v.Systems))
	for i := range v.Systems {
		s := &v.Systems[i]
		body := fleetSystemBody{
			ID: s.ID, Name: s.Name, Label: s.Label,
			Health: s.Verdict, Dots: make([]fleetDotBody, 0, len(s.Dots)),
			Above: toFleetAbove(s.Above), LocationInherited: s.LocationInherited,
		}
		if s.LocationID != nil && readable[*s.LocationID] {
			body.Location = *s.LocationID
		}
		for _, d := range s.Dots {
			body.Dots = append(body.Dots, fleetDotBody{
				Component: d.ComponentID, Name: d.Name, Health: d.Verdict,
				Primary: d.Primary, Shared: d.Shared,
			})
		}
		out.Body.Systems = append(out.Body.Systems, body)
	}
	for _, c := range v.Components {
		body := fleetComponentBody{Component: c.ID, LocationInherited: c.LocationInherited, Above: toFleetAbove(c.Above)}
		if readable[c.LocationID] {
			body.Location = c.LocationID
		}
		out.Body.Components = append(out.Body.Components, body)
	}
	return out
}

type platformSystemBody struct {
	ID     string `json:"id" doc:"The platform system's uuid: the page's health links to its system detail, where the health is explained"`
	Name   string `json:"name"`
	Health string `json:"health" doc:"The platform system's recorded health, the same one its health read serves"`
}

type platformServerBody struct {
	Component string              `json:"component" doc:"The server's platform component uuid"`
	Name      string              `json:"name" doc:"The server's platform component name"`
	Version   string              `json:"version,omitempty" doc:"The build the server runs, as its boot wrote it (server-version); absent before a boot has written it"`
	StartedAt *time.Time          `json:"started_at,omitempty" doc:"When the server's current boot started (server-started-at); uptime is read_at minus this"`
	Health    string              `json:"health" doc:"The server component's recorded health"`
	Groups    []platformPanelBody `json:"groups" doc:"The server's panels (Requests, Ingest, Queues, Retention), in order: the page renders these and has no key list of its own"`
	Alarms    []platformAlarmBody `json:"alarms" doc:"The open alarms on the server's platform component, newest first; a panel is flagged when one names a key it carries"`
}

type platformPanelKeyBody struct {
	Name        string `json:"name" doc:"The metric type's name: the key the panel's figures carry"`
	Label       string `json:"label" doc:"The metric type's label, the row's title"`
	Unit        string `json:"unit,omitempty" doc:"The metric type's unit, when it has one"`
	Description string `json:"description,omitempty" doc:"The metric type's catalog description, the row's tooltip"`
	Of          string `json:"of,omitempty" doc:"The key this one is read against, printed as a pair (connections in use of the pool's size); absent for a key read alone"`
	Rank        int    `json:"rank,omitempty" doc:"Above zero, the key is a ranked list: only its rank highest instances of the newest window are returned, highest first"`
}

type platformInstanceFigureBody struct {
	Key        string    `json:"key" doc:"The key the figure is a sample of"`
	Instance   string    `json:"instance" doc:"The series instance (a route and status class, a lane, a table, a reason); empty for an unsplit key"`
	Value      float64   `json:"value"`
	ObservedAt time.Time `json:"observed_at" doc:"When the sample was taken"`
}

type platformPanelBody struct {
	Name    string                       `json:"name" doc:"The panel's stable handle"`
	Label   string                       `json:"label" doc:"The panel's title"`
	Keys    []platformPanelKeyBody       `json:"keys" doc:"The panel's keys, in order, each with its catalog facts"`
	Figures []platformInstanceFigureBody `json:"figures" doc:"The latest sample per key and instance, in key order: a ranked key's newest window highest first, cut to its rank; any other key by instance. A key never sampled has no figure"`
}

type platformAlarmBody struct {
	Rule     string    `json:"rule,omitempty" doc:"The name of the rule that raised the alarm; absent for a hand-raised alarm"`
	Key      string    `json:"key,omitempty" doc:"The key the raising rule samples, which names the panel the alarm flags; absent for a hand-raised alarm"`
	Severity string    `json:"severity"`
	Message  string    `json:"message"`
	RaisedAt time.Time `json:"raised_at"`
}

type platformKeyBody struct {
	Name        string `json:"name" doc:"The metric type's name: the key an outpost's figures are indexed by"`
	Label       string `json:"label" doc:"The metric type's label, the column header"`
	Unit        string `json:"unit,omitempty" doc:"The metric type's unit, when it has one"`
	Description string `json:"description,omitempty" doc:"The metric type's catalog description, the column's tooltip"`
}

type platformGroupBody struct {
	Name  string            `json:"name" doc:"The group's stable handle"`
	Label string            `json:"label" doc:"The group's title over its columns"`
	Keys  []platformKeyBody `json:"keys" doc:"The group's columns, in order, each with its catalog facts"`
}

type platformFigureBody struct {
	Value      float64   `json:"value"`
	ObservedAt time.Time `json:"observed_at" doc:"When the sample was taken"`
}

type platformOutpostBody struct {
	Name            string                        `json:"name"`
	Label           string                        `json:"label"`
	Enrolled        bool                          `json:"enrolled"`
	LastHeartbeatAt *time.Time                    `json:"last_heartbeat_at,omitempty" doc:"The outpost's last heartbeat; absent when it has never sent one"`
	Component       string                        `json:"component,omitempty" doc:"The outpost's platform component uuid, where every figure has its history; absent for an outpost the boot has not yet adopted"`
	Health          string                        `json:"health,omitempty" doc:"The outpost's platform component health, which tones the row; absent without a fleet-wide component read"`
	Figures         map[string]platformFigureBody `json:"figures,omitempty" doc:"The current figure per key, by key name: a gauge's latest sample, a window count only while its window is the newest. A key the outpost has never reported, or whose last window has passed, is absent, never zero; the whole map is absent without a fleet-wide component read"`
	Loss            *float64                      `json:"loss,omitempty" doc:"The share of what the outpost's own hops (loss_hops) took in over the last hour that they lost, every kind summed per hop and composed across them as the pipeline's end to end is; 0 is healthy. Absent when nothing went in on any of them, or without a fleet-wide component read"`
}

type platformPipelineFigureBody struct {
	In   uint64   `json:"in" doc:"Items the hop took in over the span (delivery-in-count summed)"`
	Out  uint64   `json:"out" doc:"Items the hop handed on over the span (delivery-out-count summed)"`
	Loss *float64 `json:"loss,omitempty" doc:"(in - out) / in over the span's summed counts, never an average of ratios; 0 is healthy. Absent when nothing went in"`
}

type platformPipelineSpanBody struct {
	Newest   platformPipelineFigureBody `json:"newest" doc:"Each component's newest report window while it is current (within two report windows), summed; a component that stopped reporting adds nothing here, only to the last hour"`
	NewestAt *time.Time                 `json:"newest_at,omitempty" doc:"When the newest window was written, current or not"`
	LastHour platformPipelineFigureBody `json:"last_hour" doc:"Every window over the last hour, summed"`
}

type platformPipelineKindBody struct {
	Kind     string                     `json:"kind" enum:"metric,property,event,log" doc:"The kind of item, the series instance"`
	Newest   platformPipelineFigureBody `json:"newest" doc:"Each component's newest report window while it is current (within two report windows), summed; a component that stopped reporting adds nothing here, only to the last hour"`
	NewestAt *time.Time                 `json:"newest_at,omitempty" doc:"When the newest window was written, current or not"`
	LastHour platformPipelineFigureBody `json:"last_hour" doc:"Every window over the last hour, summed"`
}

type platformPipelineComponentBody struct {
	Component string                     `json:"component" doc:"The platform component that recorded this share of the hop, where its series live"`
	Name      string                     `json:"name" doc:"The component's name"`
	Kinds     []platformPipelineKindBody `json:"kinds" doc:"The component's figures per kind it carried"`
	Total     platformPipelineSpanBody   `json:"total" doc:"The component's figures, every kind summed"`
}

type platformPipelineHopBody struct {
	ID             string                          `json:"id" enum:"schedule,sim,outpost,ingest" doc:"The hop's name, as the delivery model names it"`
	Label          string                          `json:"label" doc:"The hop's title"`
	Description    string                          `json:"description" doc:"What the hop does and what counts as out and as lost there"`
	ComponentClass string                          `json:"component_class" enum:"outpost,server" doc:"Which platform components record the hop"`
	Keys           []string                        `json:"keys" doc:"The keys the hop's figures are read from, the same three on every hop"`
	Kinds          []platformPipelineKindBody      `json:"kinds" doc:"The hop's figures per kind it carried, across its components; a kind it carried nothing of is absent"`
	Total          platformPipelineSpanBody        `json:"total" doc:"The hop's figures, every kind summed"`
	ByComponent    []platformPipelineComponentBody `json:"by_component" doc:"Each component's share of the hop, in name order; the shares sum to the hop's figures"`
}

type platformPipelineEndBody struct {
	Newest   *float64 `json:"newest,omitempty" doc:"The current newest windows' end to end loss"`
	LastHour *float64 `json:"last_hour,omitempty" doc:"The last hour's end to end loss"`
}

type platformPipelineEndKindBody struct {
	Kind     string   `json:"kind" enum:"metric,property,event,log" doc:"The kind of item"`
	Newest   *float64 `json:"newest,omitempty" doc:"The current newest windows' end to end loss"`
	LastHour *float64 `json:"last_hour,omitempty" doc:"The last hour's end to end loss"`
}

type platformPipelineBody struct {
	Keys          []platformKeyBody             `json:"keys" doc:"The delivery keys' catalog facts, the explainer the page shows"`
	Hops          []platformPipelineHopBody     `json:"hops" doc:"The hops recorded today, in the order an item crosses them: the page draws these and has no hop list of its own"`
	EndToEnd      []platformPipelineEndKindBody `json:"end_to_end" doc:"Per kind any hop carried, the share lost anywhere on the path: 1 - the product of every hop's survival (1 - loss), over the hops with a loss. Absent where no hop had one"`
	EndToEndTotal platformPipelineEndBody       `json:"end_to_end_total" doc:"The same over every kind summed per hop"`
}

type platformViewOutput struct {
	Body struct {
		ReadAt      time.Time             `json:"read_at" doc:"The server's clock when the view was read: uptime and the liveness pill are both judged against it, so they read one clock"`
		Lab         bool                  `json:"lab" doc:"True when this server runs as an omniglass lab"`
		FiguresRead bool                  `json:"figures_read" doc:"True when the caller's component read reached the platform components. False means the figures, health and servers are left out because the caller may not read them, not because nothing was reported"`
		System      *platformSystemBody   `json:"system,omitempty" doc:"The platform system and its health; absent without a fleet-wide system read"`
		Servers     []platformServerBody  `json:"servers" doc:"Every server's platform component, the identity its boot wrote and its panels; empty without a fleet-wide component read"`
		Groups      []platformGroupBody   `json:"groups" doc:"The outpost table's column groups, in order: the page renders these and has no key list of its own"`
		Outposts    []platformOutpostBody `json:"outposts" doc:"One row per outpost, in name order"`
		LossHops    []string              `json:"loss_hops" doc:"The hops an outpost's loss composes: the ones its own platform component records"`
		Pipeline    *platformPipelineBody `json:"pipeline,omitempty" doc:"Lost work: each hop's in, out and loss per kind, newest window and last hour, and the end to end. Absent without a fleet-wide component read"`
	}
}

func toPlatformPipelineFigure(f storage.PlatformPipelineFigure) platformPipelineFigureBody {
	return platformPipelineFigureBody{In: f.In, Out: f.Out, Loss: f.Loss}
}

func toPlatformPipelineSpan(c storage.PlatformPipelineCell) platformPipelineSpanBody {
	return platformPipelineSpanBody{Newest: toPlatformPipelineFigure(c.Newest), NewestAt: c.NewestAt, LastHour: toPlatformPipelineFigure(c.LastHour)}
}

func toPlatformPipelineKinds(cells []storage.PlatformPipelineCell) []platformPipelineKindBody {
	out := make([]platformPipelineKindBody, 0, len(cells))
	for _, c := range cells {
		out = append(out, platformPipelineKindBody{
			Kind: string(c.Kind), Newest: toPlatformPipelineFigure(c.Newest), NewestAt: c.NewestAt, LastHour: toPlatformPipelineFigure(c.LastHour),
		})
	}
	return out
}

func toPlatformPipeline(p *storage.PlatformPipeline) *platformPipelineBody {
	out := &platformPipelineBody{
		Keys:          make([]platformKeyBody, 0, len(p.Keys)),
		Hops:          make([]platformPipelineHopBody, 0, len(p.Hops)),
		EndToEnd:      make([]platformPipelineEndKindBody, 0, len(p.EndToEnd)),
		EndToEndTotal: platformPipelineEndBody{Newest: p.EndToEndTotal.Newest, LastHour: p.EndToEndTotal.LastHour},
	}
	for _, k := range p.Keys {
		out.Keys = append(out.Keys, platformKeyBody{Name: k.Name, Label: k.Label, Unit: k.Unit, Description: k.Description})
	}
	for _, h := range p.Hops {
		body := platformPipelineHopBody{
			ID: string(h.Hop.ID), Label: h.Hop.Label, Description: h.Hop.Description, ComponentClass: h.Hop.ComponentClass,
			Keys: h.Hop.Keys(), Kinds: toPlatformPipelineKinds(h.Kinds), Total: toPlatformPipelineSpan(h.Total),
			ByComponent: make([]platformPipelineComponentBody, 0, len(h.ByComponent)),
		}
		for _, c := range h.ByComponent {
			body.ByComponent = append(body.ByComponent, platformPipelineComponentBody{
				Component: c.ComponentID, Name: c.Name, Kinds: toPlatformPipelineKinds(c.Kinds), Total: toPlatformPipelineSpan(c.Total),
			})
		}
		out.Hops = append(out.Hops, body)
	}
	for _, e := range p.EndToEnd {
		out.EndToEnd = append(out.EndToEnd, platformPipelineEndKindBody{Kind: string(e.Kind), Newest: e.Newest, LastHour: e.LastHour})
	}
	return out
}

func toPlatformViewOutput(v *storage.PlatformView, readAt time.Time, lab bool) *platformViewOutput {
	out := &platformViewOutput{}
	out.Body.ReadAt = readAt
	out.Body.Lab = lab
	out.Body.FiguresRead = v.FiguresRead
	if v.System != nil {
		out.Body.System = &platformSystemBody{ID: v.System.ID, Name: v.System.Name, Health: v.System.Verdict}
	}
	out.Body.Servers = make([]platformServerBody, 0, len(v.Servers))
	for _, s := range v.Servers {
		body := platformServerBody{Component: s.ComponentID, Name: s.Name, StartedAt: s.StartedAt, Health: s.Verdict}
		if s.Version != nil {
			body.Version = *s.Version
		}
		body.Groups = make([]platformPanelBody, 0, len(s.Groups))
		for _, g := range s.Groups {
			panel := platformPanelBody{Name: g.Name, Label: g.Label,
				Keys:    make([]platformPanelKeyBody, 0, len(g.Keys)),
				Figures: make([]platformInstanceFigureBody, 0, len(g.Figures))}
			for _, k := range g.Keys {
				panel.Keys = append(panel.Keys, platformPanelKeyBody{Name: k.Name, Label: k.Label, Unit: k.Unit,
					Description: k.Description, Of: k.Of, Rank: k.Rank})
			}
			for _, f := range g.Figures {
				panel.Figures = append(panel.Figures, platformInstanceFigureBody{Key: f.Key, Instance: f.Instance, Value: f.Value, ObservedAt: f.ObservedAt})
			}
			body.Groups = append(body.Groups, panel)
		}
		body.Alarms = make([]platformAlarmBody, 0, len(s.Alarms))
		for _, a := range s.Alarms {
			ab := platformAlarmBody{Rule: a.Rule, Severity: a.Severity, Message: a.Message, RaisedAt: a.RaisedAt}
			if a.Key != nil {
				ab.Key = *a.Key
			}
			body.Alarms = append(body.Alarms, ab)
		}
		out.Body.Servers = append(out.Body.Servers, body)
	}
	keys := map[string]platformKeyBody{}
	for _, k := range v.Keys {
		keys[k.Name] = platformKeyBody{Name: k.Name, Label: k.Label, Unit: k.Unit, Description: k.Description}
	}
	out.Body.Groups = make([]platformGroupBody, 0, len(v.Groups))
	for _, g := range v.Groups {
		body := platformGroupBody{Name: g.Name, Label: g.Label, Keys: make([]platformKeyBody, 0, len(g.Keys))}
		for _, k := range g.Keys {
			if kb, ok := keys[k]; ok {
				body.Keys = append(body.Keys, kb)
			}
		}
		out.Body.Groups = append(out.Body.Groups, body)
	}
	out.Body.LossHops = make([]string, 0, len(v.LossHops))
	for _, h := range v.LossHops {
		out.Body.LossHops = append(out.Body.LossHops, string(h))
	}
	if v.Pipeline != nil {
		out.Body.Pipeline = toPlatformPipeline(v.Pipeline)
	}
	out.Body.Outposts = make([]platformOutpostBody, 0, len(v.Outposts))
	for _, n := range v.Outposts {
		body := platformOutpostBody{Name: n.Name, Label: n.Label, Enrolled: n.Enrolled, LastHeartbeatAt: n.LastHeartbeatAt}
		if n.ComponentID != nil {
			body.Component = *n.ComponentID
		}
		if n.Verdict != nil {
			body.Health = *n.Verdict
		}
		body.Loss = n.Loss
		if n.Figures != nil {
			body.Figures = make(map[string]platformFigureBody, len(n.Figures))
			for k, f := range n.Figures {
				body.Figures[k] = platformFigureBody{Value: f.Value, ObservedAt: f.ObservedAt}
			}
		}
		out.Body.Outposts = append(out.Body.Outposts, body)
	}
	return out
}

// registerViewRoutes wires the surface-shaped reads.
func registerViewRoutes(api huma.API, a *authenticator, gw storage.Gateway, log *slog.Logger) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-fleet-view",
		Method:      http.MethodGet,
		Path:        "/views/fleet",
		Summary:     "Read the whole in-scope fleet in one call",
		Description: "Returns every in-scope location (flat, with parent and health), every in-scope system (with location and health), and one dot per component in each system. A dot carries the component id, its health, and the primary/shared flags, not a full component row. A row whose location the caller may not read says where it is in above: every location over it, outermost first, each one the caller may not read by its name and label alone. A component in no system, with no location of its own, is given where the nearest component above it with one is, and says location_inherited. The open_alarms count is the alarms open on the components the caller may read. Each tier is scoped on its own read permission: a caller who can read locations but not components gets locations with empty systems, and a caller with no scope gets an empty result, not an error. Gated by location:read.",
	}, "location", "read"), func(ctx context.Context, _ *struct{}) (*fleetViewOutput, error) {
		// Three scopes, three permissions. Resolving them separately is what
		// makes the tiers independent: Explore is a location-rooted surface,
		// so location:read is the door, but a caller's reach into systems and
		// components is their own and is injected into each query rather than
		// inherited from the door they came through.
		v, err := gw.FleetProjection(ctx,
			a.scopeFor(ctx, "location", "read"),
			a.scopeFor(ctx, "system", "read"),
			a.scopeFor(ctx, "component", "read"),
		)
		if err != nil {
			// The answer stays opaque to the caller; the cause goes to the
			// server's log, where an operator can find it (#1627).
			log.ErrorContext(ctx, "read fleet view", "error", err)
			return nil, huma.Error500InternalServerError("read fleet view")
		}
		return toFleetViewOutput(v), nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-platform-view",
		Method:      http.MethodGet,
		Path:        "/views/platform",
		Summary:     "Read Omniglass's own health in one call",
		Description: "Returns the read behind the Platform health page: the server clock (read_at), whether this is a lab, the platform system and its health, each server's running build, start time and panels (Requests, Ingest, Queues and Retention: each key's catalog facts and its latest sample per instance, a ranked key cut to the ten highest of its newest window in the database, and the open alarms on the server component with the key each one's rule samples), the outpost table's column groups with each key's catalog facts, and one row per outpost with its last heartbeat, its platform component's current figure per key (a gauge's latest sample, a window count only while its window is the newest) and its loss over its own hops, and the pipeline: each hop an item crosses, in order, with its in, out and loss per kind and per component, newest window and last hour, and the end to end. The read needs a fleet-wide platform:read, so a location-scoped holder is refused rather than shown an empty table. The platform components are unplaced, so the figures, health and servers (with their panels) need a fleet-wide component:read and the system a fleet-wide system:read; short of that each (the pipeline and the outpost loss with them) is left out, never zeroed. Gated by platform:read.",
	}, "platform", "read"), func(ctx context.Context, _ *struct{}) (*platformViewOutput, error) {
		v, err := gw.PlatformView(ctx,
			a.scopeFor(ctx, "platform", "read"),
			a.scopeFor(ctx, "system", "read"),
			a.scopeFor(ctx, "component", "read"),
		)
		if errors.Is(err, storage.ErrOutpostForbidden) {
			return nil, huma.Error403Forbidden("forbidden")
		}
		if err != nil {
			log.ErrorContext(ctx, "read platform view", "error", err)
			return nil, huma.Error500InternalServerError("read platform view")
		}
		return toPlatformViewOutput(v, time.Now().UTC(), a.lab), nil
	})
}
