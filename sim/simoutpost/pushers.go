package simoutpost

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// Pusher is one service the emulator runs beside its outpost that sends its data
// itself (#1743, #3633): a component of a profile with a push face, holding the
// bearer token the lab minted for its user this run. Name is the component's and
// its user's alike; the emulator never logs Token.
type Pusher struct {
	Name, Profile, Token string
}

// PushersEnv carries an outpost's pushers to its emulator, as FormatPushers
// writes them. The lab sets it per outpost; it is never printed.
const PushersEnv = "OMNIGLASS_SIM_PUSHERS"

// FormatPushers writes each pusher as name=profile:token, comma separated. A
// token is the scheme, its hex prefix and its base64url secret, so it carries
// none of the delimiters; ParsePushers reads it back.
func FormatPushers(ps []Pusher) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.Name + "=" + p.Profile + ":" + p.Token
	}
	return strings.Join(parts, ",")
}

// ParsePushers reads FormatPushers back. A part missing its name, profile or
// token, or a name given twice, is refused. Pure.
func ParsePushers(s string) ([]Pusher, error) {
	if s == "" {
		return nil, nil
	}
	var out []Pusher
	seen := map[string]bool{}
	for i, part := range strings.Split(s, ",") {
		name, rest, ok := strings.Cut(part, "=")
		if !ok {
			// With no "=" the whole part, token included, would be the name:
			// place it by position, never echo it.
			return nil, fmt.Errorf("sim: %s: pusher %d is not name=profile:token", PushersEnv, i+1)
		}
		prof, token, ok2 := strings.Cut(rest, ":")
		if !ok2 || name == "" || prof == "" || token == "" {
			return nil, fmt.Errorf("sim: %s: pusher %d (%q) is not name=profile:token", PushersEnv, i+1, name)
		}
		if seen[name] {
			return nil, fmt.Errorf("sim: %s: pusher %q is given twice", PushersEnv, name)
		}
		seen[name] = true
		out = append(out, Pusher{Name: name, Profile: prof, Token: token})
	}
	return out, nil
}

// pushers is the services that send their data themselves, each with the token
// minted for its user. One that only pushes answers on no address, so the
// server's list of components to serve never names it: it runs here, in an engine
// of its own. One that also answers (the support desk's health check) is served
// from that list like any component and is handed its token there.
type pushers struct {
	server string
	tokens map[string]string
	own    *sim.Engine
}

// startPushers runs each pusher that only pushes as an emulator component of its
// profile and hands it its token: its push face then pushes a record for every
// system the world says it speaks for, on its family's cadence. A pusher whose
// profile the catalog lacks or has no push face is refused, since it would never
// push. The caller stops it.
func startPushers(cat *spec.Catalog, server string, ps []Pusher, w *world.World, clock sim.Clock) (*pushers, error) {
	run := &pushers{server: server, tokens: map[string]string{}}
	var snaps []sim.ComponentSnapshot
	for _, p := range ps {
		def, ok := cat.Lookup(p.Profile)
		if !ok {
			return nil, fmt.Errorf("sim: pusher %s names profile %s, which the catalog lacks", p.Name, p.Profile)
		}
		if def.PushFace() == nil {
			return nil, fmt.Errorf("sim: pusher %s names profile %s, which has no push face", p.Name, p.Profile)
		}
		run.tokens[p.Name] = p.Token
		if len(def.Surfaces()) == 0 {
			snaps = append(snaps, sim.ComponentSnapshot{ComponentID: p.Name, Hostname: p.Name, LoopbackIP: "127.0.0.1", ProfileName: p.Profile, Version: 1})
		}
	}
	e := sim.NewEngineOver(cat)
	installWorld(e, w)
	e.SetClock(clock)
	if err := e.LoadComponents(snaps); err != nil {
		return nil, err
	}
	if len(e.Components()) != len(snaps) {
		return nil, errors.New("sim: not every pusher loaded")
	}
	if err := e.StartAll(); err != nil {
		e.StopAll()
		return nil, err
	}
	run.own = e
	run.credential(e.Components())
	return run, nil
}

// credential hands each component that is a pusher its token, by name. One that
// holds it already is left alone.
func (p *pushers) credential(components []*sim.Component) {
	for _, d := range components {
		if tok, ok := p.tokens[d.Hostname]; ok {
			d.SetPushCredential(p.server, tok)
		}
	}
}

// names is the pushers that run here, so the server can say what an operator has
// broken on each.
func (p *pushers) names() []string {
	var out []string
	for _, d := range p.own.Components() {
		out = append(out, d.Hostname)
	}
	return out
}

// impair holds what an operator has broken on the pushers that run here, by name:
// a named fault inside one, or a cut link, which nothing it sends gets through.
// Whatever is left out is put right. A fault that holds nothing is returned.
func (p *pushers) impair(stored map[string]impair.Impairment) []error {
	components := p.own.Components()
	wants, errs := operatorWants(components, stored)
	arb := p.own.Arbiter()
	arb.Set(operatorSource, wants)
	net, settled := arb.Settle(components)
	cutPushes(components, net)
	return append(errs, settled...)
}

// cutPushes stops what each component sends while its link is cut.
func cutPushes(components []*sim.Component, net map[string]impair.Impairment) {
	for _, d := range components {
		d.CutPush(net[d.ComponentID].Unplugged)
	}
}

func (p *pushers) stop() { p.own.StopAll() }
