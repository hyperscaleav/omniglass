package spec

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A product declares its ports and its own power as expressions (#3831), and
// one engine works out the rest each settle: whether each component has power,
// whether it answers on the network, and what each port says. A fault or a
// scripted problem only sets an input (a cable pulled, a port's PoE off, a
// component held off); everything that follows from it follows from the
// declarations. The words are the platform's (#3808): a port has a type and
// the protocols it carries, and the two facts a port reports are link (is the
// link up, for network) and power (is power flowing out of it, for poe and
// ac_power).

// Ports is what a product declares of its ports and its own power. The zero
// Ports is a product with no ports of its own, powered by whatever feeds it.
type Ports struct {
	// List is the component's ports.
	List []Port
	// Powered says whether the component has power, an expression over
	// PowerInput; empty is DefaultPowered. A component something holds off (an
	// operator's unplug, a scripted problem, a fault that leaves it dark, a
	// lock-up) has no power whatever this says.
	Powered string
	// Answers says whether the component answers on the network, an
	// expression over AnswerInput; empty is DefaultAnswers. A component that
	// does not answer is dark.
	Answers string
}

// The defaults every product without its own declaration gets: powered while
// every feed into it delivers (a component fed by an outlet and by PoE goes
// dark when either is cut), and answering while powered with every cable into
// it in.
const (
	DefaultPowered = "outlet && poe"
	DefaultAnswers = "powered && cable"
)

// PoweredExpr is the component's power expression, the default when it
// declares none.
func (p Ports) PoweredExpr() string {
	if p.Powered == "" {
		return DefaultPowered
	}
	return p.Powered
}

// AnswersExpr is the component's answer expression, the default when it
// declares none.
func (p Ports) AnswersExpr() string {
	if p.Answers == "" {
		return DefaultAnswers
	}
	return p.Answers
}

// Port is one port of a component.
type Port struct {
	// Name is the port as the component names it (ge2), or an outlet by the
	// id a power dependency names it by ("1").
	Name string
	// Type is the port type: rj45, sfp or iec-outlet.
	Type string
	// Protocols are what the port carries: network, poe, ac_power.
	Protocols []string
	// Peer is the state path holding the hostname of what is plugged into the
	// port, its far end. Empty for an outlet, whose loads are the platform's
	// power dependencies.
	Peer string
	// Inputs are the port's inputs by name, each read from a state path: what
	// a fault sets. A cable input reads "in" or "pulled"; the far end reads
	// whether its cable is in from it.
	Inputs map[string]string
	// Values are what the port says, worked out each settle.
	Values []PortValue
}

// PortValue is one thing a port says, link or power, as an expression over
// PortInput.
type PortValue struct {
	// Name is link (a port carrying network) or power (a port carrying poe or
	// ac_power). A port with a power value feeds its far end.
	Name string
	// Expr is the expression, true or false.
	Expr string
	// Holds are the state paths the engine holds while the value is false: a
	// port with no link reads link down, a port delivering no power reads 0.
	Holds []FaultPin
}

// Value is the port's value of that name, false when it says none.
func (p Port) Value(name string) (PortValue, bool) {
	i := slices.IndexFunc(p.Values, func(v PortValue) bool { return v.Name == name })
	if i < 0 {
		return PortValue{}, false
	}
	return p.Values[i], true
}

// PortInput is what a port value's expression reads.
type PortInput struct {
	Powered bool              `expr:"powered" doc:"whether the port's component has power"`
	Input   map[string]string `expr:"input" doc:"the port's inputs by name, as its component's state holds them (a pin a fault holds counts at once)"`
	Peer    PeerInput         `expr:"peer" doc:"what is plugged into the port; nothing this simulator serves reads powered and answering"`
}

// PeerInput is the far end of a port, as its value reads it.
type PeerInput struct {
	Powered bool `expr:"powered" doc:"whether what is plugged in has power"`
	Answers bool `expr:"answers" doc:"whether what is plugged in answers on the network"`
}

// PowerInput is what a component's power expression reads.
type PowerInput struct {
	Fed    bool `expr:"fed" doc:"something feeds the component power: an outlet, or a port carrying PoE"`
	Outlet bool `expr:"outlet" doc:"every outlet feeding it is on, and it has booted since; true when no outlet feeds it"`
	PoE    bool `expr:"poe" doc:"every port feeding it PoE delivers power; true when none does"`
	Cable  bool `expr:"cable" doc:"every port it is plugged into has its cable in"`
}

// AnswerInput is what a component's answer expression reads.
type AnswerInput struct {
	Powered bool `expr:"powered" doc:"whether the component has power"`
	Cable   bool `expr:"cable" doc:"every port it is plugged into has its cable in"`
}

func declaredEnv[T any](site string) expression.Env {
	return expression.MustEnv[T](expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...), expression.WithSite(site))
}

var (
	portEnv   = declaredEnv[PortInput]("sim-port")
	powerEnv  = declaredEnv[PowerInput]("sim-power")
	answerEnv = declaredEnv[AnswerInput]("sim-answers")
)

// EvalPort works out one port value.
func EvalPort(source string, in PortInput) (bool, error) { return runBool(source, portEnv, in) }

// EvalPowered works out a component's power.
func EvalPowered(source string, in PowerInput) (bool, error) { return runBool(source, powerEnv, in) }

// EvalAnswers works out whether a component answers.
func EvalAnswers(source string, in AnswerInput) (bool, error) { return runBool(source, answerEnv, in) }

func runBool(source string, env expression.Env, in any) (bool, error) {
	p, err := expression.Compile(source, env)
	if err != nil {
		return false, err
	}
	out, err := p.Run(in)
	if err != nil {
		return false, err
	}
	return out.(bool), nil
}

// The names an expression reads that tie it to another value: a port value's
// own component's power and its far end's, a component's feeds.
const (
	ReadsPowered     = "powered"
	ReadsPeerPowered = "peer.powered"
	ReadsPeerAnswers = "peer.answers"
	ReadsFeeds       = "feeds" // fed, outlet or poe
)

// PortReads is what a port value's expression reads of other values.
func PortReads(source string) ([]string, error) { return reads(source, portEnv) }

// PoweredReads is what a power expression reads of other values.
func PoweredReads(source string) ([]string, error) { return reads(source, powerEnv) }

// AnswersReads is what an answer expression reads of other values.
func AnswersReads(source string) ([]string, error) { return reads(source, answerEnv) }

func reads(source string, env expression.Env) ([]string, error) {
	root, _, err := expression.ParseTree(source, env)
	if err != nil {
		return nil, err
	}
	w := &readWalker{seen: map[string]bool{}}
	ast.Walk(&root, w)
	out := make([]string, 0, len(w.seen))
	for k := range w.seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

type readWalker struct{ seen map[string]bool }

func (w *readWalker) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		switch n.Value {
		case "powered":
			w.seen[ReadsPowered] = true
		case "fed", "outlet", "poe":
			w.seen[ReadsFeeds] = true
		}
	case *ast.MemberNode:
		id, ok := n.Node.(*ast.IdentifierNode)
		if !ok || id.Value != "peer" {
			return
		}
		// A peer read the engine cannot name stands for both.
		switch prop, _ := n.Property.(*ast.StringNode); {
		case prop != nil && prop.Value == "powered":
			w.seen[ReadsPeerPowered] = true
		case prop != nil && prop.Value == "answers":
			w.seen[ReadsPeerAnswers] = true
		default:
			w.seen[ReadsPeerPowered], w.seen[ReadsPeerAnswers] = true, true
		}
	}
}

// portTypes are the port types and the protocols each may carry, the
// platform's catalog (#3808).
var portTypes = map[string][]string{
	"iec-outlet": {"ac_power"},
	"rj45":       {"network", "poe"},
	"sfp":        {"network"},
}

// facts are the values a port says and the protocols that give each.
var facts = map[string][]string{
	"link":  {"network"},
	"power": {"poe", "ac_power"},
}

// validatePorts refuses a declaration the engine could not work out: an
// expression that does not compile, a power expression that reads its own
// power, a port with no name or one named twice, a type or protocol outside
// the platform's words, a value its protocols do not give, an input or a hold
// its state does not hold, or a hold on one of its own inputs.
func validatePorts(family string, state map[string]any, p Ports) error {
	if _, err := expression.Compile(p.PoweredExpr(), powerEnv); err != nil {
		return fmt.Errorf("family %q power: %w", family, err)
	}
	if _, err := expression.Compile(p.AnswersExpr(), answerEnv); err != nil {
		return fmt.Errorf("family %q answers: %w", family, err)
	}
	seen := map[string]bool{}
	for _, port := range p.List {
		where := fmt.Sprintf("family %q port %q", family, port.Name)
		switch {
		case port.Name == "":
			return fmt.Errorf("family %q has a port with no name", family)
		case seen[port.Name]:
			return fmt.Errorf("family %q lists port %q twice", family, port.Name)
		case portTypes[port.Type] == nil:
			return fmt.Errorf("%s: type %q is not a port type (%s)", where, port.Type, strings.Join(sortedKeys(portTypes), ", "))
		case port.Peer != "" && !stateHas(state, port.Peer):
			return fmt.Errorf("%s: its peer %s is not in its state", where, port.Peer)
		}
		seen[port.Name] = true
		for _, proto := range port.Protocols {
			if !slices.Contains(portTypes[port.Type], proto) {
				return fmt.Errorf("%s: a %s port carries no %s", where, port.Type, proto)
			}
		}
		inputs := map[string]bool{}
		for name, path := range port.Inputs {
			if !stateHas(state, path) {
				return fmt.Errorf("%s: input %s reads %s, which its state does not hold", where, name, path)
			}
			inputs[path] = true
		}
		values := map[string]bool{}
		for _, v := range port.Values {
			give := facts[v.Name]
			switch {
			case give == nil:
				return fmt.Errorf("%s: a port says link or power, not %q", where, v.Name)
			case values[v.Name]:
				return fmt.Errorf("%s says %s twice", where, v.Name)
			case !slices.ContainsFunc(port.Protocols, func(p string) bool { return slices.Contains(give, p) }):
				return fmt.Errorf("%s says %s and carries none of %s", where, v.Name, strings.Join(give, ", "))
			}
			values[v.Name] = true
			if _, err := expression.Compile(v.Expr, portEnv); err != nil {
				return fmt.Errorf("%s %s: %w", where, v.Name, err)
			}
			for _, h := range v.Holds {
				if !stateHas(state, h.Path) {
					return fmt.Errorf("%s %s holds %s, which its state does not hold", where, v.Name, h.Path)
				}
				if inputs[h.Path] {
					return fmt.Errorf("%s %s holds %s, one of its own inputs", where, v.Name, h.Path)
				}
			}
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
