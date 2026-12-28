package profile

import (
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// builder turns a profile's settings into the family the engine runs, checking
// each against the state and the blocks as it goes.
type builder struct {
	r     *report
	state state
	since string // the path an uptime counts from, "" for none
	// parts are the blocks each change uses, by the change's name.
	parts map[string][]part
	// fixed are the writes of each route that sets no field, by its match: what a
	// platform may ask for as a reboot.
	fixed map[string]func(spec.Component) []surface.Change
}

func build(r *report, f file) spec.Spec {
	b := f.Spec
	if b.Version != FormatVersion {
		r.say(b.At.on("version"), "this build reads version %d of the format, not %d", FormatVersion, b.Version)
	}
	root := group(r, b.State, "state")
	uptimePath := ""
	if b.Uptime != nil {
		uptimePath = b.Uptime.Path.s
	}
	bd := &builder{r: r, state: shapeOf(root, uptimePath), parts: map[string][]part{}, fixed: map[string]func(spec.Component) []surface.Change{}}
	bd.checkState(b, root)
	s := spec.Spec{
		Name: f.Name.s, State: root,
		Identity: spec.Identity{Manufacturer: b.Manufacturer.s, Model: b.Model.s, ComponentType: b.ComponentType.s, Summary: f.Label.s, BootDelay: b.BootDelay.d},
		Models:   bd.models(b.Models, b.At.on("models")),
	}
	if b.Uptime != nil {
		bd.state.has(r, b.Uptime.Since, kindNumber)
		bd.since = b.Uptime.Since.s
		s.Elapsed = []spec.Elapsed{{Path: uptimePath, Since: bd.since}}
	}
	for _, c := range b.Changes {
		s.Ticks = append(s.Ticks, bd.change(c, root))
	}
	bd.faces(b.Faces, &s)
	s.Managed = bd.managed(b.Managed)
	if len(r.found) == 0 {
		if _, err := spec.NewFamily(s); err != nil {
			r.say(f.At.on("name"), "%v", err)
		}
	}
	return s
}

func (b *builder) checkState(sp body, root map[string]any) {
	for _, name := range []string{"request", "let", "block"} {
		if _, ok := root[name]; ok {
			b.r.say(lineOf(sp.State, name), "state cannot hold a group named %s: a value read from %s. is something else", name, name)
		}
	}
	if status, ok := root["status"].(map[string]any); ok && status["sim"] != nil {
		b.r.say(lineOf(sp.State, blockRoot), "%s is where a block keeps its own notes: leave it out", blockRoot)
	}
	if sp.Uptime != nil {
		if stored := shapeOf(root, "").kinds[sp.Uptime.Path.s]; stored != kindNone {
			b.r.say(sp.Uptime.Path.line, "%s is worked out, so state should not hold it too", sp.Uptime.Path.s)
		}
	}
}

// lineOf is the line a path is given on in a tree of settings.
func lineOf(n *yaml.Node, path string) int {
	line := n.Line
	for _, seg := range strings.Split(path, ".") {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == seg {
				line, n = n.Content[i].Line, n.Content[i+1]
				break
			}
		}
	}
	return line
}

// stateNames checks the name of each part of a state path. A path is split at
// its dots, so a value under any other name could not be read.
func stateNames(r *report, n *yaml.Node) {
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; !identifier.MatchString(k.Value) {
			r.say(k.Line, "a name in state is letters, digits and _, and starts with no digit, not %q", k.Value)
		}
		stateNames(r, n.Content[i+1])
	}
}

// group is a node that must be a tree of settings, empty when it is not.
func group(r *report, n *yaml.Node, what string) map[string]any {
	if n == nil {
		return map[string]any{}
	}
	if m, ok := tree(r, n).(map[string]any); ok {
		stateNames(r, n)
		return m
	}
	r.say(n.Line, "%q should be a group of names and values", what)
	return map[string]any{}
}

func (b *builder) models(in []model, line int) []spec.Model {
	if len(in) == 0 {
		b.r.say(line, "a profile simulates at least one product: list it under models")
	}
	seen := map[string]bool{}
	return spec.Table(in, func(m model) spec.Model {
		if seen[m.Product.s] {
			b.r.say(m.Product.line, "product %s is listed twice", m.Product.s)
		}
		seen[m.Product.s] = true
		out := spec.Model{Product: m.Product.s, Model: m.Model.s, Summary: m.Summary.s}
		if m.State != nil {
			out.State = group(b.r, m.State, "state")
			for path, k := range shapeOf(out.State, "").kinds {
				if w := (word{path, lineOf(m.State, path)}); b.state.has(b.r, w) && b.state.kinds[path] != k {
					b.r.say(w.line, "%s holds %s, and this product gives it %s", path, b.state.kinds[path], k)
				}
			}
		}
		return out
	})
}

// protocols are the ones a profile can serve. The rest still need a Go family.
var protocols = []string{"http", "snmp", "websocket", "icmp"}

func (b *builder) faces(in []face, s *spec.Spec) {
	var oids []func(spec.Component) []surface.OID
	names, routes, served := map[string]bool{}, map[string]bool{}, false
	for _, f := range in {
		if names[f.Name.s] {
			b.r.say(f.Name.line, "two faces are named %s", f.Name.s)
		}
		names[f.Name.s] = true
		if f.Protocol.s == "http" {
			if served {
				b.r.say(f.At.line, "a profile has one http face: its routes would be served on every one")
			}
			served = true
		}
		i := b.face(f)
		s.Interfaces = append(s.Interfaces, i)
		if err := wire.ValidateInterfaces(s.Interfaces); err != nil {
			b.r.say(f.At.line, "%v", err)
			s.Interfaces = s.Interfaces[:len(s.Interfaces)-1]
		}
		for _, rt := range f.Routes {
			if routes[rt.Match.s] {
				b.r.say(rt.Match.line, "route %s is listed twice", rt.Match.s)
				continue
			}
			routes[rt.Match.s] = true
			out := b.route(rt)
			if _, err := spec.NewFamily(spec.Spec{Name: "this", Interfaces: []wire.Interface{{Protocol: "http"}}, HTTP: []spec.HTTPRoute{out}}); err != nil {
				b.r.say(rt.Match.line, "%s is not a route: write it as GET /api/status", rt.Match.s)
			}
			s.HTTP = append(s.HTTP, out)
		}
		if f.Protocol.s == "snmp" {
			oids = append(oids, b.oids(f))
		}
	}
	if len(oids) > 0 {
		s.Surface = func(d spec.Component) spec.Surface {
			var out []surface.OID
			for _, f := range oids {
				out = append(out, f(d)...)
			}
			return spec.Surface{OIDs: out}
		}
	}
}

func (b *builder) face(f face) wire.Interface {
	i := wire.Interface{Name: f.Name.s, Protocol: f.Protocol.s, Port: f.Port, TLS: f.TLS, Doc: wire.Doc{Summary: f.Summary.s}}
	switch {
	case !slices.Contains(protocols, f.Protocol.s):
		b.r.say(f.Protocol.line, "a profile cannot serve %q: it serves %s", f.Protocol.s, list(protocols))
	case f.Protocol.s != "icmp" && (f.Port < 1 || f.Port > 65535):
		b.r.say(f.At.on("port"), "a %s face needs a port from 1 to 65535", f.Protocol.s)
	}
	for _, only := range []struct {
		setting, protocol string
		given             bool
	}{
		{"feed", "http", f.Feed != nil}, {"routes", "http", len(f.Routes) > 0}, {"socket", "websocket", f.Socket != nil},
		{"system", "snmp", f.System != nil}, {"values", "snmp", len(f.Values) > 0},
	} {
		if only.given && f.Protocol.s != only.protocol {
			b.r.say(f.At.on(only.setting), "%s belongs on a face of protocol %s, not %s", only.setting, only.protocol, f.Protocol.s)
		}
	}
	if a := f.Auth; a != nil {
		if t := a.Type.s; t != "" && t != "basic" && t != "header" {
			b.r.say(a.Type.line, "a profile cannot ask for a login of type %q: it takes basic or header", t)
		}
		i.Auth = wire.Auth{Type: a.Type.s, DefaultUser: a.User.s, DefaultPassword: a.Password.s, Realm: a.Realm.s, Header: a.Header.s, APIKey: a.Key.s,
			Community: a.Community.s, RefusedCommunity: a.RefusedCommunity.s, Enforce: a.Type.s != ""}
	}
	if e := f.Feed; e != nil {
		i.Events = wire.Events{Path: e.Path.s, RetryMS: e.RetryMS, Paths: b.paths(e.Paths), DropPath: e.DropPath.s}
	}
	if w := f.Socket; w != nil {
		i.WebSocket = wire.WebSocket{Path: w.Path.s, Paths: b.paths(w.Paths), Settable: b.paths(w.Settable), DropPath: w.DropPath.s}
	}
	return i
}

// paths checks a list of state paths and gives them as text.
func (b *builder) paths(in []word) []string {
	var out []string
	for _, w := range in {
		b.state.has(b.r, w)
		out = append(out, w.s)
	}
	return out
}

var oidShape = regexp.MustCompile(`^\d+(\.\d+)+$`)

// oids are what an snmp face answers: the system group, then its own values.
func (b *builder) oids(f face) func(spec.Component) []surface.OID {
	if f.System != nil {
		b.state.has(b.r, f.System.Descr, kindText)
		b.state.has(b.r, f.System.Uptime, kindNumber)
	}
	seen := map[string]bool{}
	for _, v := range f.Values {
		switch {
		case !oidShape.MatchString(v.OID.s):
			b.r.say(v.OID.line, "%q is not an OID: write its numbers with dots between them", v.OID.s)
		case seen[v.OID.s]:
			b.r.say(v.OID.line, "OID %s is listed twice", v.OID.s)
		}
		seen[v.OID.s] = true
		b.state.has(b.r, v.From, kindText)
	}
	return func(d spec.Component) []surface.OID {
		var out []surface.OID
		if s := f.System; s != nil {
			out = snmp.System{Descr: func() string { return spec.String(d, s.Descr.s) }, UptimeSeconds: func() int64 { return spec.Int64(d, s.Uptime.s) },
				DescrPath: s.Descr.s, UptimePath: s.Uptime.s}.OIDs()
		}
		for _, v := range f.Values {
			out = append(out, surface.Text(v.OID.s, func() string { return spec.String(d, v.From.s) }).At(v.From.s))
		}
		return out
	}
}

func (b *builder) managed(m *managed) *spec.ManagedFace {
	if m == nil {
		return nil
	}
	out := &spec.ManagedFace{}
	if v := m.Volume; v != nil {
		for _, w := range v.Paths {
			b.state.has(b.r, w, kindNumber)
		}
		if len(v.Paths) == 0 || v.OutOf <= 0 {
			b.r.say(v.At.line, "a volume needs at least one path, and out_of above 0")
			return out
		}
		out.Volume = func(d spec.Component) (float64, bool) { return spec.Float(d, v.Paths[0].s) / v.OutOf, true }
		out.SetVolume = func(_ spec.Component, ratio float64) []surface.Change {
			var all []surface.Change
			for _, w := range v.Paths {
				all = append(all, surface.Change{Path: w.s, Value: int64(math.Round(ratio * v.OutOf))})
			}
			return all
		}
	}
	if m.Reboot.s != "" {
		out.Reboot = b.fixed[m.Reboot.s]
		switch {
		case out.Reboot == nil && len(b.fixed) == 0:
			b.r.say(m.Reboot.line, "reboot should name a route that sets no field, and no route here does that")
		case out.Reboot == nil:
			b.r.say(m.Reboot.line, "reboot should name a route that sets no field: %s", strings.Join(slices.Sorted(maps.Keys(b.fixed)), ", "))
		}
	}
	return out
}
