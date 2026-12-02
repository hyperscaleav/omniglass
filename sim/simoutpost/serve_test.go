package simoutpost

import (
	"fmt"
	"net"
	"testing"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest"
)

// probeApplier is a network applier that, on every apply, tries the one
// component's face the way an outpost's first probe would, and remembers
// whether it answered while the plan that impairs the component went in.
type probeApplier struct {
	target   string
	impaired string
	// answeredAtImpair is whether the face answered when the plan impairing
	// the component was applied; seen is whether such a plan was applied.
	answeredAtImpair bool
	seen             bool
}

func (p *probeApplier) Apply(plan impair.Plan) error {
	for _, a := range plan.Unplugged {
		if a.String() == p.impaired {
			p.seen = true
			p.answeredAtImpair = answers(p.target)
		}
	}
	return nil
}
func (p *probeApplier) Clear() error { return nil }

// #2469: a simulator restarted with an impairment stored for a component must
// hold that impairment before the component serves its first answer, so the
// outpost's first probe never reads the component healthy.
func TestAStoredImpairmentIsAppliedBeforeTheComponentServes(t *testing.T) {
	cat, err := component.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	const product = "boreal-edge-86"
	r, ok := cat.ForProduct(product)
	if !ok {
		t.Fatalf("the catalog simulates no %s", product)
	}
	port := 0
	for _, iface := range r.Definition.Surfaces() {
		if iface.Protocol == "http" && !iface.TLS {
			port = iface.Port
			break
		}
	}
	if port == 0 {
		t.Fatalf("%s has no plain HTTP face", product)
	}
	const shift = 23000
	ip := simtest.ClaimLoopback(t)
	ap := &probeApplier{impaired: ip, target: net.JoinHostPort(ip, fmt.Sprint(port+shift))}

	e := sim.NewEngineOver(cat)
	e.SetPortMap(sim.PrivilegedPortShift(shift))
	t.Cleanup(e.StopAll)
	arb := e.Arbiter()
	impairs := newImpairer(ap, true)
	arb.SetNet(impairs)

	snaps := []sim.ComponentSnapshot{{ComponentID: "c1", Hostname: "display-1", LoopbackIP: ip,
		ProfileName: r.Definition.ID(), Product: product, Version: 1}}
	operator := map[string]sim.Want{"c1": {Impairment: impair.Impairment{Unplugged: true}}}
	if err := serveFleet(e, arb, snaps, operator); err != nil {
		t.Fatal(err)
	}
	if !ap.seen {
		t.Fatal("the stored impairment was never applied")
	}
	if ap.answeredAtImpair {
		t.Error("the component already answered when its stored impairment went in: a first probe would read it healthy")
	}
	eventually(t, "the component to serve", func() bool { return answers(ap.target) })
}
