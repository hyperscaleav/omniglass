package devseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
)

// The simulated fleet: every dev-seed component whose product the simulator
// serves gets a loopback address and endpoints on the dev outpost, so a lab
// (omniglass lab run, whose outpost runs the simulator in process) collects for
// real. The endpoints target the profiles' real ports, which a simulator in a
// container binds; seed-dev --sim-port-offset lifts them for one run
// unprivileged on a host.

// simSecrets are the platform secrets the simulated fleet's attaches
// reference (simfleet.AttachSecret), each holding what the simulated face
// demands: the SNMP community, and the http attaches' credentials (#902). A
// test holds each to the profiles it is attached to.
var simSecrets = []storage.SecretSpec{
	{Name: simfleet.CommunitySecret, Label: "Simulated fleet SNMP community", SecretType: "snmp-community",
		OwnerKind: "platform", Fields: map[string]string{"community": "public"}},
	{Name: simfleet.KestrelLoginSecret, Label: "Simulated Kestrel bar login", SecretType: "basic-auth",
		OwnerKind: "platform", Fields: map[string]string{"username": "admin", "password": "kestrel"}},
	{Name: simfleet.CensusKeySecret, Label: "Simulated Tessellate sensor api key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "census-lab-key"}},
	{Name: simfleet.UCCTokenSecret, Label: "Simulated UCC platform api token", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "ucc-lab-token"}},
	{Name: simfleet.SchedTokenSecret, Label: "Simulated scheduling service api token", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "sched-lab-token"}},
	{Name: simfleet.CastKeySecret, Label: "Simulated Boreal Cast player api key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "boreal-cast-key"}},
	{Name: simfleet.RecordingKeySecret, Label: "Simulated recording service api key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "recording-lab-key"}},
	{Name: simfleet.SupportKeySecret, Label: "Simulated support desk api key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "support-lab-key"}},
	{Name: simfleet.BorealLoginSecret, Label: "Simulated Boreal display login", SecretType: "basic-auth",
		OwnerKind: "platform", Fields: map[string]string{"username": "admin", "password": "boreal"}},
	{Name: simfleet.FerriteLoginSecret, Label: "Simulated Ferrite PDU login", SecretType: "basic-auth",
		OwnerKind: "platform", Fields: map[string]string{"username": "ferrite", "password": "ferrite"}},
	{Name: simfleet.GantryLoginSecret, Label: "Simulated Gantry switch login", SecretType: "basic-auth",
		OwnerKind: "platform", Fields: map[string]string{"username": "gantry", "password": "gantry"}},
	{Name: simfleet.CaptureKeySecret, Label: "Simulated Shinra Capture appliance key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "capture-lab-key"}},
	{Name: simfleet.BasaltAgentKeySecret, Label: "Simulated Basalt lectern agent key", SecretType: "api-key",
		OwnerKind: "platform", Fields: map[string]string{"key": "basalt-agent-key"}},
	{Name: simfleet.LyraLoginSecret, Label: "Simulated Lyra Assist transmitter login", SecretType: "basic-auth",
		OwnerKind: "platform", Fields: map[string]string{"username": "lyra", "password": "lyra"}},
}

// SimSecretSpecs is a copy of the platform secrets the simulated fleet's
// attaches reference, for a harness that lands a simulated component through
// the API rather than the dev seed (the lab's driver cost sweep, #1871).
func SimSecretSpecs() []storage.SecretSpec {
	out := make([]storage.SecretSpec, len(simSecrets))
	for i, s := range simSecrets {
		s.Fields = maps.Clone(s.Fields)
		out[i] = s
	}
	return out
}

func endpointTarget(params []byte) string {
	var p struct {
		Target string `json:"target"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Target
}

// seedSimSecrets lands the fixture's simulated secrets of one kind through the
// gateway: the platform ones (planted false) or the copies planted below the
// platform (planted true, #168), each owned by the location or component its
// Owner key names. A secret that exists is kept, so a re-run changes nothing.
func seedSimSecrets(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, locIDs, compIDs map[string]string, planted bool) error {
	all := scope.Set{All: true}
	for _, s := range doc.SimSecrets {
		if (s.OwnerKind != "" && s.OwnerKind != "platform") != planted {
			continue
		}
		spec, err := s.secretSpec(locIDs, compIDs)
		if err != nil {
			return err
		}
		if _, err := gw.CreateSecret(ctx, actorID, spec, all, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrSecretExists) {
			return fmt.Errorf("devseed: create simulated secret %s (%s): %w", s.Name, spec.OwnerKind, err)
		}
	}
	return nil
}

// seedSimEndpoints lands the fixture's extra simulated endpoints (#1059): the
// platform secrets they reference, then each endpoint as a driver attach at its
// component's simulated address (the host an endpoint the plan gave it already
// targets), the driver's declared port lifted as the simulator lifts it, on
// the dev outpost, with its ssh host key pinned where the fixture names one
// (#1078). Idempotent: a secret that exists is kept, and a component that
// already holds an endpoint of the driver's transport is left alone, so a
// re-run changes nothing. Runs after seedSimFleet, which gives every simulated
// component its address. The copies planted below the platform (#168) are not
// seeded here: an attach takes the nearest secret of a name, and these
// endpoints want the platform's (#820), so they land after every endpoint (seedSimSecrets).
// outpostOf is the outpost a component's endpoint is placed on, by its id.
func seedSimEndpoints(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, locIDs, compIDs map[string]string, portOffset int, outpostOf func(compID string) *string) error {
	all := scope.Set{All: true}
	if err := seedSimSecrets(ctx, gw, actorID, doc, locIDs, compIDs, false); err != nil {
		return err
	}
	if len(doc.SimEndpoints) == 0 {
		return nil
	}
	drivers, err := gw.ListDrivers(ctx)
	if err != nil {
		return fmt.Errorf("devseed: list drivers: %w", err)
	}
	specs := map[string]*driver.Spec{}
	for _, d := range storage.InEffect(drivers, func(d storage.Driver) (string, string) { return d.Namespace, d.Name }) {
		if len(d.Spec) == 0 {
			continue
		}
		spec, err := driver.Parse(d.Spec)
		if err != nil {
			return fmt.Errorf("devseed: parse driver %s: %w", d.Name, err)
		}
		specs[d.Name] = spec
	}
	endpoints, err := gw.ListEndpoints(ctx, all)
	if err != nil {
		return fmt.Errorf("devseed: list endpoints: %w", err)
	}
	shift := sim.PrivilegedPortShift(portOffset)
	if shift == nil {
		shift = func(p int) int { return p } // the simulator binds the profiles' own ports
	}
	for _, se := range doc.SimEndpoints {
		compID, ok := compIDs[se.Component]
		if !ok {
			return fmt.Errorf("devseed: simulated endpoint references unknown component key %q", se.Component)
		}
		if se.Driver == "" {
			if err := seedSimProbe(ctx, gw, actorID, se, compID, endpoints, outpostOf(compID)); err != nil {
				return err
			}
			continue
		}
		spec, ok := specs[se.Driver]
		if !ok {
			return fmt.Errorf("devseed: simulated endpoint on %s names driver %q, which has no spec", se.Component, se.Driver)
		}
		host, held := "", false
		for _, e := range endpoints {
			if e.ComponentID == nil || *e.ComponentID != compID {
				continue
			}
			if e.Transport == spec.Transport {
				held = true
			}
			if h := storage.TargetHost(endpointTarget(e.Params)); strings.HasPrefix(h, "127.60.") {
				host = h
			}
		}
		if held {
			continue
		}
		// A push endpoint (#1024) is the server's, dialing nothing: no host,
		// no port, no outpost.
		push := transport.IsPush(spec.Transport)
		if host == "" && !push {
			return fmt.Errorf("devseed: simulated endpoint on %s: the component has no simulated address", se.Component)
		}
		inputs := map[string]string{}
		if !push {
			inputs["host"] = host
		}
		for _, in := range spec.Inputs {
			if in.Name == "port" && in.Default != "" {
				port, err := strconv.Atoi(in.Default)
				if err != nil {
					return fmt.Errorf("devseed: driver %s port default %q: %w", se.Driver, in.Default, err)
				}
				inputs["port"] = strconv.Itoa(shift(port))
			}
		}
		for k, v := range se.Inputs {
			inputs[k] = v
		}
		comp, drv := compID, se.Driver
		placed := outpostOf(compID)
		if push {
			placed = nil
		}
		created, err := gw.CreateEndpoint(ctx, actorID, storage.EndpointSpec{
			Driver: &drv, Inputs: inputs, Label: se.Label, Component: &comp, Outpost: placed, Choice: storage.AnyOutpost, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
		}, all)
		if err != nil {
			return fmt.Errorf("devseed: create simulated %s endpoint on %s: %w", se.Driver, se.Component, err)
		}
		// Pinned once, at creation: a re-run skips the endpoint above, so a
		// key an operator trusted since is never put back.
		if se.HostKey != "" {
			if _, err := gw.RetryEndpoint(ctx, actorID, created.ID, storage.RetryPin{HostKey: se.HostKey}, all, all); err != nil {
				return fmt.Errorf("devseed: pin the host key of the simulated %s endpoint on %s: %w", se.Driver, se.Component, err)
			}
		}
	}
	return nil
}

// seedSimProbe lands a fixture's bare probe (#1370): an endpoint of the
// transport alone, no driver, targeting the component's simulated address on
// the dev outpost. Its target is the host, which is what an icmp probe pings.
// Idempotent: a component already holding an endpoint of the transport is
// left alone.
func seedSimProbe(ctx context.Context, gw storage.Gateway, actorID string, se SimEndpoint, compID string, endpoints []storage.Endpoint, outpost *string) error {
	if se.Transport == "" {
		return fmt.Errorf("devseed: simulated endpoint on %s names neither a driver nor a transport", se.Component)
	}
	host := ""
	for _, e := range endpoints {
		if e.ComponentID == nil || *e.ComponentID != compID {
			continue
		}
		if e.Transport == se.Transport {
			return nil
		}
		if h := storage.TargetHost(endpointTarget(e.Params)); strings.HasPrefix(h, "127.60.") {
			host = h
		}
	}
	if host == "" {
		return fmt.Errorf("devseed: simulated %s probe on %s: the component has no simulated address", se.Transport, se.Component)
	}
	all := scope.Set{All: true}
	comp := compID
	if _, err := gw.CreateEndpoint(ctx, actorID, storage.EndpointSpec{
		Transport: se.Transport, Label: se.Label, Component: &comp, Outpost: outpost, Choice: storage.AnyOutpost,
		Params: []byte(fmt.Sprintf(`{"target":%q}`, host)), SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all); err != nil {
		return fmt.Errorf("devseed: create simulated %s probe on %s: %w", se.Transport, se.Component, err)
	}
	return nil
}
