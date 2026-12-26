package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// The reachability read BFF: a per-component, per-endpoint composition of the
// verdict property (endpoint-reachable), the layer signals (the raw icmp/tcp probe
// results, properties since #1592, each timed by its metric), and the recent
// transition history the availability strip reads. It is a plain typed Huma GET (no ViewResult framework exists), gated by component:read
// and scope-injected through GetComponent: an out-of-scope component is a
// non-disclosing 404, so the sample reads below only ever run on a verified,
// in-scope component. Read-only: no engine, bus, or write-path is touched.

// reachHistoryWindow bounds the transition history returned for the strip.
const reachHistoryWindow = 24 * time.Hour

// The reasons a verdict is still null (reachEndpointBody.Pending, #981).
const (
	pendingNoOutpost     = "no-outpost"
	pendingAwaitingProbe = "awaiting-probe"
)

// verdictKey is the property sample that carries the per-endpoint reach
// verdict; responsiveKey and authKey are the layer-7 rungs beside it (#812).
// sessionStateKey and sessionReasonKey are a held session's state and why
// (ADR-0150, ADR-0155), rejectionKey the gate a terminal refusal holds
// (ADR-0158) and rejectionReasonKey why it holds (#1110); the console's
// session pill, ladder and refusal notice read them (#1059). Each is the
// probekeys declaration the outpost emits from, ruled outpost-only there (#1080).
const (
	verdictKey          = probekeys.EndpointReachable
	responsiveKey       = probekeys.EndpointResponsive
	responsiveReasonKey = probekeys.EndpointResponsiveReason
	authKey             = probekeys.EndpointAuthenticated
	sessionStateKey     = probekeys.SessionState
	sessionReasonKey    = probekeys.SessionReason
	rejectionKey        = probekeys.EndpointRejection
	rejectionReasonKey  = probekeys.EndpointRejectionReason
)

// reachLayer describes one probe layer the panel gates on: its state property
// (a word, stored on change) and the companion metric that carries a timing
// detail on every tick (#1592).
type reachLayer struct {
	Layer     string // the layer word: "ping" (L3) or "port" (L4)
	SignalKey string // the state property key (icmp-reachable up/down, tcp-open open/closed)
	TimingKey string // the companion timing metric (icmp-rtt-avg / tcp-connect-time)
}

// reachLayers is the fixed probe-layer order, L3 then L4.
var reachLayers = []reachLayer{
	{Layer: "ping", SignalKey: probekeys.ICMPReachable, TimingKey: probekeys.ICMPRTTAvg},
	{Layer: "port", SignalKey: probekeys.TCPOpen, TimingKey: probekeys.TCPConnectTime},
}

type reachReadingBody struct {
	Value string    `json:"value" doc:"The latest stored reachability value (up/down)"`
	TS    time.Time `json:"ts" doc:"When the reachability last changed: one is stored only on a transition, so an endpoint's freshness is last_seen, not this"`
	// Reason is set on the responsive reading of a udp or snmp endpoint.
	Reason     string     `json:"reason,omitempty" doc:"Why the transport rung reads as it does (endpoint-responsive-reason), on a udp or snmp endpoint's responsive reading: refused (the port answered ICMP port-unreachable, so it is closed), timeout (silence, which proves nothing about the host), or responded. While a refusal holds and nothing is sent it starts with held: and names the class and since when; once ping stops answering the reading is down and the reason says so (held: auth since T, and ping stopped answering at T). Absent on a reading stored before the outpost wrote a reason"`
	ObservedAt *time.Time `json:"observed_at,omitempty" required:"false" doc:"When the reading was last observed: the last run that delivered it, which advances while the reading stands still (ts is when it last changed). On the authenticated reading it is when that answer was last given. Absent until a run delivers it, on the responsive reading while a refusal holds that rung, which the probe then no longer climbs, and on the authenticated reading while the sign-in itself is refused, which is then not sent again"`
	// Untried is set on the authenticated reading alone (#4021).
	Untried bool `json:"untried,omitempty" doc:"On the authenticated reading only: true while the sign-in is not being tried, because the transport rung under it is down (the responsive reading, else the tcp connect) or a refusal holds that rung. value, ts and observed_at then carry the last answer given, not a current one. A refusal of the sign-in itself does not set it: that answer stands"`
}

type reachLayerBody struct {
	Layer  string    `json:"layer" doc:"The probe layer word (ping, port, or request: a udp endpoint's request or an snmp endpoint's get answered)"`
	Check  string    `json:"check" doc:"The property_type key of the primary signal"`
	Value  string    `json:"value" doc:"The latest signal value in the property's own words: up or down for ping, open or closed for port, up or down for request"`
	Detail string    `json:"detail,omitempty" doc:"A human timing detail (rtt / connect time), when present"`
	TS     time.Time `json:"ts" doc:"When the signal last changed: one is stored only on a transition, so an endpoint's freshness is last_seen, not this"`
	// ObservedAt is when a probe run last delivered the signal (#3091).
	ObservedAt *time.Time `json:"observed_at,omitempty" required:"false" doc:"When the signal was last observed: the last probe run that delivered it, which advances while the signal stands still (ts is when it last changed). Absent until a probe run delivers it"`
}

type reachHistoryBody struct {
	TS    time.Time `json:"ts"`
	Value string    `json:"value"`
}

// reachSessionBody is an endpoint's held session (#1059): the latest
// session-state, when it changed, and the session-reason beside it.
type reachSessionBody struct {
	State  string    `json:"state" enum:"establishing,up,recovering,down,rejected" doc:"The held session's latest state (session-state): establishing, up, recovering, down, or rejected (a refusal retrying cannot fix; the outpost dials no more until the endpoint's connection fingerprint moves)"`
	TS     time.Time `json:"ts" doc:"When the session last changed state: a state is stored only on a transition, so a session is judged by the endpoint's last_seen, not by this"`
	Reason string    `json:"reason,omitempty" doc:"Why the session is in its state (session-reason), the reason of its latest transition; a rejected session's is its class and the component's own text (auth: auth rejected), scrubbed by the outpost of anything it sent. Cut to 500 characters; the property's series keeps the whole"`
}

// reachRejectionBody is the gate a terminal refusal holds (ADR-0158): the
// rung and the class of endpoint-rejection, never its fingerprint, a key
// refusal's two keys (#1078), and why it holds and since when (#1110), served
// whether or not the endpoint holds a session.
type reachRejectionBody struct {
	Rung       string    `json:"rung" enum:"reachable,responsive,authenticated" doc:"The ladder rung the refusal holds: responsive for a host key, certificate or protocol refusal, authenticated for a credential. Nothing at or above it is attempted until the connection fingerprint moves"`
	Class      string    `json:"class" doc:"The refusal's class: auth, host-key, certificate or protocol"`
	Reason     string    `json:"reason,omitempty" doc:"Why the gate holds (endpoint-rejection-reason): the class and the component's own text (auth: the agent answered authorizationError for the community), scrubbed by the outpost of anything it sent. Published beside the gate by whatever the outpost was connecting with, its reachability probe, a poll or a held session, so an endpoint holding no session still says why it was refused. Absent when the outpost recorded none (a gate published before it did). Cut to 500 characters; the property's series keeps the whole"`
	TS         time.Time `json:"ts" doc:"When the outpost last published the gate: a retry that lifts it and a refusal that sets it again each move it"`
	PinnedKey  string    `json:"pinned_key,omitempty" doc:"A refusal of a changed key only (class host-key, or certificate for a pinned tls key): the SHA256 fingerprint of the key the endpoint pins, as the outpost refused against it. Present with offered_key or not at all"`
	OfferedKey string    `json:"offered_key,omitempty" doc:"A refusal of a changed key only: the SHA256 fingerprint of the key the component offered instead. Trusting it is POST /endpoints/{endpoint}:retry with this exact value as host_key (a tls or https endpoint also takes it as certificate); while the refusal holds, any other value is refused (409)"`
}

// reachGateReasonBody is a reason other than a refusal the endpoint's gate
// holds (#1650): its kind, since when, and the task that added it.
type reachGateReasonBody struct {
	Kind      string    `json:"kind" doc:"The reason's kind: disrupted, a disruptive command (a reboot) delivered to the endpoint's component, which lifts on the endpoint's first up reading after the command type's quiet period or at its hold backstop; unreachable, two consecutive down readings from the endpoint's reachability probe, which lifts on its next up reading; upstream, a component the endpoint's component is reached through (a path dependency, #1652) has a closed gate on this outpost, which holds the endpoint's probes as well as its polls until the upstream opens, then lifts on the endpoint's own next up reading (at once when it has no probe)"`
	Since     time.Time `json:"since" doc:"When the reason began: for disrupted, the command's delivery; for unreachable, the first of the down readings that closed the gate; for upstream, when the upstream's gate closed this endpoint's"`
	Source    string    `json:"source" doc:"What added the reason: for disrupted, the command (command-<id>); for unreachable, the reachability probe's task id; for upstream, the uuid of the component it is held by: the root of the chain (a gateway behind a gateway names the one whose own gate is closed), or the direct upstream once that one opens and waits on its own probe. An upstream the caller may not read (component:read) leaves it empty and is named by component and component_label alone; one since deleted leaves all three empty: the reason still says the endpoint is held upstream"`
	Component string    `json:"component,omitempty" doc:"An upstream reason only: the name of the component the endpoint is held by; absent once that one is deleted, and for every other kind"`
	Label     string    `json:"component_label,omitempty" doc:"That component's current label; absent when it has none"`
}

// reachTLSBody is the handshake and certificate of an endpoint over the tls
// handshake (tls #1035, https #902): how it verifies, the key it pins, the
// latest handshake time, and the certificate's expiry and days left.
type reachTLSBody struct {
	Mode        string     `json:"mode" doc:"How the endpoint's connections judge the certificate (its driver's tls-mode input, verify when none is set): verify (against the outpost's system roots, the server name the host), pin (the public key trusted on first use, any other refused) or skip (nothing checked, the operator's explicit choice)"`
	Key         string     `json:"key,omitempty" doc:"The public key the endpoint pins (tls-certificate), a SHA256 fingerprint; served in pin mode alone, and absent before first use"`
	HandshakeMS *float64   `json:"handshake_ms,omitempty" doc:"The latest probe's handshake time in milliseconds (tls-handshake-time); absent until the component answers one"`
	Expires     *time.Time `json:"expires,omitempty" doc:"The not-after of the certificate the latest probe accepted (tls-certificate-expiry); absent until one is accepted, and while a certificate gate holds (the probe then connects only, so the value would be the last accepted certificate's, not the one offered now)"`
	DaysLeft    *float64   `json:"days_left,omitempty" doc:"Days from the latest probe to that not-after (tls-certificate-days-left), negative once expired: the number a threshold rule reads. Absent when expires is"`
}

type reachEndpointBody struct {
	ID            string                `json:"id" doc:"The endpoint's uuid, the address its custom methods take (POST /endpoints/{endpoint}:retry)"`
	Endpoint      string                `json:"endpoint" doc:"The endpoint's derived name (its transport)"`
	Label         string                `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset, and the row then reads the derived name verbatim"`
	Transport     string                `json:"transport" doc:"The transport (icmp, tcp, ...)"`
	Address       string                `json:"address,omitempty" doc:"The probed address (target[:port]) from the endpoint params"`
	Driver        string                `json:"driver,omitempty" doc:"The driver that reads this endpoint, by name; absent when none does, as on a probe"`
	Outpost       string                `json:"outpost,omitempty" doc:"The outpost that probes this endpoint; absent when the server does, or when nothing does"`
	Placement     *placementBody        `json:"placement,omitempty" doc:"Where outpost came from: the endpoint's own pin, a binding on a component or location above it, the platform binding, or the default. A console reads it to say where the outpost was set"`
	CollectedBy   string                `json:"collected_by,omitempty" enum:"outpost,server,none" doc:"Who probes this endpoint: its outpost, the server (an endpoint with no outpost while server collection is on, or one pinned to the server), or none (no outpost and server collection is off). Absent on a push endpoint, which nothing probes"`
	LastSeen      *time.Time            `json:"last_seen,omitempty" doc:"When the endpoint last delivered a batch, by the server's clock and to within a few seconds, whatever it carried (any lane, any series, an unchanged value); absent until one lands"`
	Reason        string                `json:"reason,omitempty" doc:"Why the probe reads as it does (endpoint-responsive-reason) on a transport that is not udp or snmp (those say it on the responsive reading): the probe's own word, such as refused or timeout, or the sentence the server's address guard gives when it will not dial the address (the server does not connect to loopback addresses). Absent until a probe has landed one. Cut to 500 characters"`
	Reachability  *reachReadingBody     `json:"reachability" doc:"The latest reachability reading (up or down), or null if none yet (pending says why)"`
	Pending       string                `json:"pending,omitempty" enum:"no-outpost,awaiting-probe" doc:"Why reachability is null, present only while it is: no-outpost, the endpoint has no outpost assigned and server collection is off, so nothing probes it (assign it to an outpost, or turn server collection on); awaiting-probe, an outpost or the server collects it and its first probe has not landed. Absent once a reachability exists, and on a push endpoint, which has no reachability to wait for. Derived at read time, not stored"`
	Responsive    *reachReadingBody     `json:"responsive,omitempty" doc:"The layer-7 responds rung (the protocol itself answered), when a probe has climbed it"`
	Authenticated *reachReadingBody     `json:"authenticated,omitempty" doc:"The auth rung (the probe's credential was accepted, or a held session's login passed), present only when a credential was tried"`
	Session       *reachSessionBody     `json:"session,omitempty" doc:"The endpoint's held session, while it is configured to hold one (a standing listen task, or a driver declaring a session): its latest state, when it changed, and why"`
	Rejection     *reachRejectionBody   `json:"rejection,omitempty" doc:"The gate a terminal refusal holds on the endpoint, its rung, class and reason, whether or not the endpoint holds a session (a reachability probe's refusal gates it too); absent when none holds"`
	GateReasons   []reachGateReasonBody `json:"gate_reasons,omitempty" doc:"Every reason other than a refusal the endpoint's gate holds (the gate is a reason set, #1650), most causal first as the outpost published them: while any holds, due polls are held (poll-held-count), and a command or run now answers at once with the reason. Absent when none holds; a refusal is rejection"`
	TLS           *reachTLSBody         `json:"tls,omitempty" doc:"A tls or https endpoint's handshake and certificate: its verification mode, pinned key, handshake time, expiry and days left; absent on every other transport"`
	Webhook       *endpointWebhookBody  `json:"webhook,omitempty" doc:"A webhook endpoint's block (#1024): a push endpoint has no ladder and reads last_seen (last heard) in place of a reachability, never down for silence; its scheme, whether it is signed, its token's secret and what its scheme refused. Absent on every dialed transport"`
	Layers        []reachLayerBody      `json:"layers" doc:"The per-layer probe signals that compose the reachability"`
	History       []reachHistoryBody    `json:"history" doc:"The recent reachability transitions, oldest first, for the availability strip"`
}

type reachabilityOutput struct {
	Body struct {
		Component string              `json:"component"`
		Endpoints []reachEndpointBody `json:"endpoints"`
	}
}

// registerReachabilityRoutes wires the per-component reachability read, the
// operator-facing surface over the collection verdict data.
func registerReachabilityRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-reachability",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/reachability",
		Summary:     "Read a component's per-endpoint reachability",
		Description: "Composes, per endpoint, the latest reachability, the probe-layer signals that compose it, and the recent reachability transitions for the availability strip. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*reachabilityOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		ifaces, err := gw.ListComponentEndpoints(ctx, comp.ID)
		if err != nil {
			if refErr, ok := mapRefErr(err); ok {
				return nil, refErr
			}
			return nil, huma.Error500InternalServerError("read reachability")
		}
		serverOn, err := gw.ServerCollectionEnabled(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read the collection settings")
		}
		out := &reachabilityOutput{}
		out.Body.Component = comp.Name
		out.Body.Endpoints = make([]reachEndpointBody, 0, len(ifaces))
		for i := range ifaces {
			row, err := composeEndpoint(ctx, gw, comp.ID, ifaces[i], reachHistoryWindow, serverOn)
			if err != nil {
				// mapRefErr first: comp.ID is always a uuid (GetComponent
				// above already resolved it), so LatestProperty/
				// LatestMetricInstance/PropertyTransitions inside
				// composeEndpoint can never actually be ambiguous today,
				// but each runs through the same bare-name resolver every
				// other component route does, and a future caller must not
				// silently regress to a 500 (ruling 1, #627).
				if refErr, ok := mapRefErr(err); ok {
					return nil, refErr
				}
				return nil, huma.Error500InternalServerError("read reachability")
			}
			out.Body.Endpoints = append(out.Body.Endpoints, row)
		}
		placements := make([]*placementBody, 0, len(out.Body.Endpoints))
		for i := range out.Body.Endpoints {
			placements = append(placements, out.Body.Endpoints[i].Placement)
		}
		if err := a.scrubPlacements(ctx, gw, placements...); err != nil {
			return nil, err
		}
		if err := nameUpstreams(ctx, gw, a.scopeFor(ctx, "component", "read"), out.Body.Endpoints); err != nil {
			return nil, huma.Error500InternalServerError("read reachability")
		}
		return out, nil
	})
}

// nameUpstreams serves the name and label of each upstream reason's component
// beside the uuid the outpost published as its source (#1652). A component
// outside the caller's read keeps the name and label and loses the uuid, since
// it touched the component being read (ADR-3869). One that is gone leaves all
// three absent; the reason itself stays, since the endpoint is held upstream
// whoever holds it. Every source is looked up together, once per read.
func nameUpstreams(ctx context.Context, gw storage.Gateway, read scope.Set, rows []reachEndpointBody) error {
	var ids []string
	upstream := func(visit func(r *reachGateReasonBody)) {
		for i := range rows {
			for j := range rows[i].GateReasons {
				if r := &rows[i].GateReasons[j]; r.Kind == "upstream" && r.Source != "" {
					visit(r)
				}
			}
		}
	}
	upstream(func(r *reachGateReasonBody) { ids = append(ids, r.Source) })
	if len(ids) == 0 {
		return nil
	}
	names, err := gw.ComponentNames(ctx, ids)
	if err != nil {
		return err
	}
	labels, err := gw.EntityLabels(ctx, ids)
	if err != nil {
		return err
	}
	readable, err := gw.InScopeIDs(ctx, "component", ids, read)
	if err != nil {
		return err
	}
	upstream(func(r *reachGateReasonBody) {
		id := r.Source
		r.Component, r.Label = names[id], labels[id]
		if r.Component == "" || !readable[id] {
			r.Source = ""
		}
	})
	return nil
}

// composeEndpoint assembles one endpoint's reachability row from the property and
// metric sinks. All reads are keyed by the verified component name and the
// endpoint name (the sample instance). Each reading is timed by its own
// series' observed stamp (#3091).
func composeEndpoint(ctx context.Context, gw storage.Gateway, comp string, it storage.ComponentEndpoint, window time.Duration, serverOn bool) (reachEndpointBody, error) {
	row := reachEndpointBody{
		ID:        it.ID,
		Endpoint:  it.Name,
		Label:     it.Label,
		Transport: it.Transport,
		Address:   addressFromParams(it.Params),
		Driver:    it.Driver,
		Outpost:   it.OutpostName,
		Placement: toPlacementBody(it.Placement),
		Layers:    []reachLayerBody{},
		History:   []reachHistoryBody{},
	}

	row.LastSeen = it.LastSeenAt
	if !transport.IsPush(it.Transport) {
		switch {
		case it.OutpostName != "":
			row.CollectedBy = storage.CollectedByOutpost
		case serverOn:
			row.CollectedBy = storage.CollectedByServer
		default:
			row.CollectedBy = storage.CollectedByNone
		}
	}
	if transport.IsPush(it.Transport) {
		row.Placement = nil // nothing places a push endpoint
		// A push endpoint has nothing to dial: no verdict, no layers, no
		// history, only when it was last heard and how it is authenticated.
		w, err := gw.GetEndpointWebhook(ctx, it.ID)
		if err != nil {
			return row, err
		}
		row.Webhook = webhookBody(w)
		return row, nil
	}

	verdict, err := gw.LatestProperty(ctx, comp, verdictKey, it.Name)
	if err != nil {
		return row, err
	}
	if verdict != nil {
		row.Reachability = &reachReadingBody{Value: verdict.Value, TS: verdict.TS, ObservedAt: verdict.ObservedAt}
	}
	row.Pending = pendingReason(row.CollectedBy, row.Reachability)
	responsive, err := gw.LatestProperty(ctx, comp, responsiveKey, it.Name)
	if err != nil {
		return row, err
	}
	if responsive != nil {
		row.Responsive = &reachReadingBody{Value: responsive.Value, TS: responsive.TS, ObservedAt: responsive.ObservedAt}
		if datagramTransport(it.Transport) {
			why, err := gw.LatestProperty(ctx, comp, responsiveReasonKey, it.Name)
			if err != nil {
				return row, err
			}
			if why != nil {
				row.Responsive.Reason = capReason(why.Value)
			}
		}
	}
	if !datagramTransport(it.Transport) {
		why, err := gw.LatestProperty(ctx, comp, responsiveReasonKey, it.Name)
		if err != nil {
			return row, err
		}
		if why != nil {
			row.Reason = capReason(why.Value)
		}
	}
	authed, err := gw.LatestProperty(ctx, comp, authKey, it.Name)
	if err != nil {
		return row, err
	}
	if authed != nil {
		row.Authenticated = &reachReadingBody{Value: authed.Value, TS: authed.TS, ObservedAt: authed.ObservedAt}
	}
	// A session is served only while the endpoint is configured to hold one:
	// teardown publishes no state (ADR-0150), so a session nobody holds keeps
	// its last one, and a rejected that outlived its listener would stand
	// beside a Retry that can change nothing.
	var state *storage.PropertySample
	if it.HoldsSession {
		state, err = gw.LatestProperty(ctx, comp, sessionStateKey, it.Name)
		if err != nil {
			return row, err
		}
	}
	if state != nil {
		row.Session = &reachSessionBody{State: state.Value, TS: state.TS}
		why, err := gw.LatestProperty(ctx, comp, sessionReasonKey, it.Name)
		if err != nil {
			return row, err
		}
		if why != nil {
			row.Session.Reason = capReason(why.Value)
		}
	}
	gate, err := gw.LatestProperty(ctx, comp, rejectionKey, it.Name)
	if err != nil {
		return row, err
	}
	if gate != nil {
		row.Rejection = parseRejection(gate.Value)
		row.GateReasons = parseGateReasons(gate.Value)
	}
	// The gate and its reason, served whatever holds a session (#1110): a
	// probe's refusal has no session-reason to say why, and its notice and
	// Retry key on the gate. The reason is read only while a gate holds, so
	// a lifted gate's last one is never served beside nothing.
	if row.Rejection != nil {
		// The refusal holds the responsive rung and every rung above it
		// (ADR-0158), so the probe no longer climbs to it: its last reading
		// freezes, and a probe run times nothing about it (#3091).
		if row.Responsive != nil && row.Rejection.Rung == "responsive" {
			row.Responsive.ObservedAt = nil
		}
		// A refused sign-in is not sent again, so a run that restates the
		// held answer is no new one (#4021): ts says when it was given.
		if row.Authenticated != nil && row.Rejection.Rung == "authenticated" {
			row.Authenticated.ObservedAt = nil
		}
		row.Rejection.TS = gate.TS
		why, err := gw.LatestProperty(ctx, comp, rejectionReasonKey, it.Name)
		if err != nil {
			return row, err
		}
		if why != nil {
			row.Rejection.Reason = capReason(why.Value)
		}
	}
	if transport.UsesTLS(it.Transport) {
		if row.TLS, err = composeTLS(ctx, gw, comp, it, row.Rejection); err != nil {
			return row, err
		}
	}

	for _, l := range reachLayers {
		signal, err := gw.LatestProperty(ctx, comp, l.SignalKey, it.Name)
		if err != nil {
			return row, err
		}
		if signal == nil {
			continue
		}
		lb := reachLayerBody{Layer: l.Layer, Check: l.SignalKey, Value: signal.Value, TS: signal.TS, ObservedAt: signal.ObservedAt}
		timing, err := gw.LatestMetricInstance(ctx, comp, l.TimingKey, it.Name)
		if err != nil {
			return row, err
		}
		if timing != nil {
			lb.Detail = fmt.Sprintf("%.1f ms", timing.Value)
		}
		row.Layers = append(row.Layers, lb)
	}

	if timingKey, ok := requestTimingKey[it.Transport]; ok && row.Responsive != nil {
		lb, err := composeRequestLayer(ctx, gw, comp, it.Name, row.Responsive, timingKey)
		if err != nil {
			return row, err
		}
		row.Layers = append(row.Layers, lb)
	}

	if row.Authenticated != nil {
		row.Authenticated.Untried = signInUntried(row)
	}

	transitions, err := gw.PropertyTransitions(ctx, comp, verdictKey, it.Name, window)
	if err != nil {
		return row, err
	}
	for _, tr := range transitions {
		row.History = append(row.History, reachHistoryBody{TS: tr.TS, Value: tr.Value})
	}
	return row, nil
}

// signInUntried reports a sign-in that is not being tried (#4021): it is
// attempted only once the transport answers (ADR-0158), so above a down
// transport rung the stored answer is an earlier one. The rung is the
// responsive verdict where one landed, else the tcp connect. A refusal rules
// first: one at the sign-in keeps its answer standing, one below it holds the
// sign-in untried whatever the rung last read.
func signInUntried(row reachEndpointBody) bool {
	if gate := row.Rejection; gate != nil {
		return gate.Rung != "authenticated"
	}
	if row.Responsive != nil {
		return row.Responsive.Value != collection.VerdictUp
	}
	for _, l := range row.Layers {
		if l.Check == probekeys.TCPOpen {
			return l.Value != collection.PortOpen
		}
	}
	return false
}

// pendingReason says why an endpoint has no verdict yet: nothing collecting it
// (no outpost, and server collection off) means nothing will ever probe it,
// while an outpost or the server just has not landed its first probe. A row
// with a verdict is waiting on nothing (#981).
func pendingReason(collectedBy string, verdict *reachReadingBody) string {
	switch {
	case verdict != nil:
		return ""
	case collectedBy == storage.CollectedByNone:
		return pendingNoOutpost
	default:
		return pendingAwaitingProbe
	}
}

// udpResponseKey and snmpResponseKey time an answered request rung (#1037,
// #821), ruled outpost-only like every probe timing.
const (
	udpResponseKey  = probekeys.UDPResponseTime
	snmpResponseKey = probekeys.SNMPResponseTime
)

// requestTimingKey is each transport whose rung is a request answered, where
// an open port cannot be detected, and the timing its answers land.
var requestTimingKey = map[string]string{"udp": udpResponseKey, "snmp": snmpResponseKey}

// composeRequestLayer serves a request-rung endpoint's transport rung (udp
// #1037, snmp #821): an open port cannot be detected, so the gate is the
// driver's request answered (snmp's a get), read off endpoint-responsive. It
// is timed by the latest timing only while answered: an unanswered probe
// lands no time, so the last one belongs to an earlier answer and is not
// served as this probe's.
func composeRequestLayer(ctx context.Context, gw storage.Gateway, comp, instance string, responsive *reachReadingBody, timingKey string) (reachLayerBody, error) {
	lb := reachLayerBody{Layer: "request", Check: responsiveKey, TS: responsive.TS, ObservedAt: responsive.ObservedAt}
	lb.Value = collection.PingDown
	if responsive.Value != collection.VerdictUp {
		return lb, nil
	}
	lb.Value = collection.PingUp
	timing, err := gw.LatestMetricInstance(ctx, comp, timingKey, instance)
	if err != nil {
		return lb, err
	}
	if timing != nil {
		lb.Detail = fmt.Sprintf("%.1f ms", timing.Value)
	}
	return lb, nil
}

// The tls facts a probe and a session land (#1035), each the probekeys
// declaration the outpost emits from, ruled outpost-only there. tlsKeyKey is the
// property the pin rides (served as the pin in force, EndpointKeyPin).
const (
	tlsKeyKey       = probekeys.TLSCertificate
	tlsExpiryKey    = probekeys.TLSCertificateExpiry
	tlsDaysLeftKey  = probekeys.TLSCertificateDaysLeft
	tlsHandshakeKey = probekeys.TLSHandshakeTime
)

// composeTLS reads a tls endpoint's facts: the mode off its params (verify
// when none is set), the pinned key (in pin mode alone: a key left from an
// earlier pin plays no part in verifying or skipping), and the latest
// handshake, expiry and days left. While a certificate gate holds, the probe
// connects only, so the last accepted certificate's facts freeze: they are
// withheld rather than served as the certificate the component offers now.
func composeTLS(ctx context.Context, gw storage.Gateway, comp string, it storage.ComponentEndpoint, gate *reachRejectionBody) (*reachTLSBody, error) {
	var p struct {
		Mode string `json:"tls-mode"`
	}
	_ = json.Unmarshal(it.Params, &p)
	out := &reachTLSBody{Mode: p.Mode}
	if out.Mode == "" {
		out.Mode = "verify"
	}
	if out.Mode == "pin" {
		// The pin in force: the operator's declared key (set through
		// :retry), else the one the outpost trusted on first use. The
		// observed series alone would keep the first-use key after an
		// operator accepts a new one, since a delivered pin is not
		// published back (ADR-0161).
		key, err := gw.EndpointKeyPin(ctx, comp, it.Name, it.Transport)
		if err != nil {
			return nil, err
		}
		out.Key = key
	}
	metrics := map[string]**float64{tlsHandshakeKey: &out.HandshakeMS}
	if gate == nil || gate.Class != "certificate" {
		expiry, err := gw.LatestProperty(ctx, comp, tlsExpiryKey, it.Name)
		if err != nil {
			return nil, err
		}
		if expiry != nil {
			if at, err := time.Parse(time.RFC3339, expiry.Value); err == nil {
				out.Expires = &at
			}
		}
		metrics[tlsDaysLeftKey] = &out.DaysLeft
	}
	for key, into := range metrics {
		m, err := gw.LatestMetricInstance(ctx, comp, key, it.Name)
		if err != nil {
			return nil, err
		}
		if m != nil {
			v := m.Value
			*into = &v
		}
	}
	return out, nil
}

// maxReasonRunes bounds the session reason the read serves (#1059): a
// refusal carries the component's own text, and a line answer may run to
// 64 KiB, which the console would render on every row showing it. The full
// text stays on the property's own series.
const maxReasonRunes = 500

// capReason cuts a reason past maxReasonRunes on a rune boundary and says so.
func capReason(s string) string {
	if utf8.RuneCountInString(s) <= maxReasonRunes {
		return s
	}
	return string([]rune(s)[:maxReasonRunes]) + "…"
}

// parseRejection reads an endpoint-rejection value (rejection.Parse) into the
// rung and class it holds at, with a key refusal's two keys. The fingerprint
// is dropped: a digest of the connection's inputs, it is the outpost's to compare
// and says nothing an operator acts on. Anything else (none, a malformed
// value, a rung the ladder does not have) is no gate.
func parseRejection(v string) *reachRejectionBody {
	g, ok := rejection.Parse(v)
	if !ok {
		return nil
	}
	return &reachRejectionBody{Rung: g.Rung, Class: g.Class, PinnedKey: g.PinnedKey, OfferedKey: g.OfferedKey}
}

// parseGateReasons reads the reasons other than a refusal out of an
// endpoint-rejection value (rejection.ParseSet), nil when none holds.
func parseGateReasons(v string) []reachGateReasonBody {
	_, _, others := rejection.ParseSet(v)
	var out []reachGateReasonBody
	for _, r := range others {
		out = append(out, reachGateReasonBody{Kind: r.Kind, Since: r.Since, Source: r.Source})
	}
	return out
}

// addressFromParams renders the probed address from an endpoint's params
// jsonb: target, with :port appended when the params carry one. An empty or
// unparseable params yields an empty address (real field only, never invented).
func addressFromParams(params []byte) string {
	if len(params) == 0 {
		return ""
	}
	var p struct {
		Target string          `json:"target"`
		Port   json.RawMessage `json:"port"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Target == "" {
		return ""
	}
	if port := portString(p.Port); port != "" {
		return p.Target + ":" + port
	}
	return p.Target
}

// portString normalizes a port that may be a JSON number or string.
func portString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil && n.String() != "" {
		return n.String()
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return ""
}

// datagramTransport is a transport whose request rung is a datagram exchange,
// where the outpost stores why the rung read down (#2567).
func datagramTransport(t string) bool { return t == "udp" || t == "snmp" }
