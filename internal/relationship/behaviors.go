package relationship

import (
	"fmt"
	"slices"
)

// Behavior is one thing a relationship type passes on, with its parameters.
// The set is closed: a behavior the code does not know is refused, so a
// catalog row can only recombine what is built.
type Behavior struct {
	Name string `yaml:"name" json:"name"`
	// Scopes is explains' parameter: where a downstream alarm is a
	// consequence of an upstream one.
	Scopes []string `yaml:"scopes,omitempty" json:"scopes,omitempty"`
	// Mode and Triggers are takes_down's: whole or in_band, and on what.
	Mode     string   `yaml:"mode,omitempty" json:"mode,omitempty"`
	Triggers []string `yaml:"triggers,omitempty" json:"triggers,omitempty"`
	// Things and To are inherits': what flows, and to which end.
	Things []string `yaml:"things,omitempty" json:"things,omitempty"`
	To     string   `yaml:"to,omitempty" json:"to,omitempty"`
}

// The behaviors the code owns.
const (
	BehaviorExplains             = "explains"
	BehaviorTakesDown            = "takes_down"
	BehaviorGates                = "gates"
	BehaviorRoutesValues         = "routes_values"
	BehaviorReadsThrough         = "reads_through"
	BehaviorRoutesCommands       = "routes_commands"
	BehaviorRoutesDeclaredValues = "routes_declared_values"
	BehaviorInherits             = "inherits"
)

var (
	explainScopes = []string{"instance_state", "routed_values", "sent_commands", "slot_fill"}
	takeDownModes = []string{"whole", "in_band"}
	takeDownOn    = []string{"command_on_instance", "upstream_reboot", "upstream_absent", "upstream_dark"}
)

// Has reports whether the type carries the behavior.
func (t Type) Has(behavior string) bool {
	return slices.ContainsFunc(t.Behaviors, func(b Behavior) bool { return b.Name == behavior })
}

func (b Behavior) validate() error {
	plain := len(b.Scopes) == 0 && b.Mode == "" && len(b.Triggers) == 0 && len(b.Things) == 0 && b.To == ""
	switch b.Name {
	case BehaviorExplains:
		if len(b.Scopes) == 0 || b.Mode != "" || len(b.Triggers) != 0 || len(b.Things) != 0 || b.To != "" {
			return fmt.Errorf("explains takes scopes and nothing else")
		}
		for _, s := range b.Scopes {
			if !slices.Contains(explainScopes, s) {
				return fmt.Errorf("explains scope %q; want one of %v", s, explainScopes)
			}
		}
	case BehaviorTakesDown:
		if !slices.Contains(takeDownModes, b.Mode) || len(b.Triggers) == 0 || len(b.Scopes) != 0 || len(b.Things) != 0 || b.To != "" {
			return fmt.Errorf("takes_down takes a mode (whole or in_band) and triggers")
		}
		for _, tr := range b.Triggers {
			if !slices.Contains(takeDownOn, tr) {
				return fmt.Errorf("takes_down trigger %q; want one of %v", tr, takeDownOn)
			}
		}
	case BehaviorInherits:
		if len(b.Things) == 0 || (b.To != "upstream" && b.To != "downstream") || len(b.Scopes) != 0 || b.Mode != "" || len(b.Triggers) != 0 {
			return fmt.Errorf("inherits takes things and to (upstream or downstream)")
		}
	case BehaviorGates, BehaviorRoutesValues, BehaviorReadsThrough, BehaviorRoutesCommands, BehaviorRoutesDeclaredValues:
		if !plain {
			return fmt.Errorf("%s takes no parameters", b.Name)
		}
	default:
		return fmt.Errorf("unknown behavior %q", b.Name)
	}
	return nil
}
