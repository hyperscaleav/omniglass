package settings

import (
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/egress"

	"github.com/danielgtaylor/huma/v2"
)

// ErrUnknownNamespace is returned when a write targets a namespace not in the
// Settings struct. The API maps it to 404.
var ErrUnknownNamespace = errors.New("settings: unknown namespace")

// FieldError is a per-field validation failure (an unknown key, or a value that
// fails the field's schema). The API maps it to 422.
type FieldError struct {
	Namespace string
	Key       string
	Message   string
	// Safe marks a message that quotes a number the operator typed and nothing
	// secret, so an env load may show it whole.
	Safe bool
}

func (e *FieldError) Error() string {
	return fmt.Sprintf("settings: %s.%s: %s", e.Namespace, e.Key, e.Message)
}

// reg backs the per-namespace schemas reflected from the Settings sub-struct
// types. Built once and reused across validations.
var reg = huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)

// Validate checks a merge-patch against a namespace's schema before it is stored.
// A null value is a delete (always valid, skipped). A non-null value must target a
// known field and pass that field's reflected schema (type, enum, pattern). An
// unknown namespace is ErrUnknownNamespace; an unknown key or bad value is a
// *FieldError.
func Validate(namespace string, patch map[string]any) error {
	t, ok := namespaceType[namespace]
	if !ok {
		return ErrUnknownNamespace
	}
	schema := huma.SchemaFromType(reg, t)
	for key, val := range patch {
		if val == nil {
			continue // null = delete
		}
		val = withoutNulls(val)
		prop, ok := schema.Properties[key]
		if !ok {
			return &FieldError{Namespace: namespace, Key: key, Message: "unknown setting"}
		}
		res := &huma.ValidateResult{}
		pb := huma.NewPathBuffer([]byte(namespace+"."+key), 0)
		huma.Validate(reg, prop, pb, huma.ModeWriteToServer, val, res)
		if len(res.Errors) > 0 {
			return &FieldError{Namespace: namespace, Key: key, Message: res.Errors[0].Error()}
		}
		if check, ok := valueChecks[namespace+"."+key]; ok {
			if err := check(val); err != nil {
				var se *safeError
				return &FieldError{Namespace: namespace, Key: key, Message: err.Error(), Safe: errors.As(err, &se)}
			}
		}
	}
	return nil
}

// withoutNulls is a patch value with every nested null dropped: a merge
// patch deletes the key a null names at any depth, so there is nothing of it
// left to validate.
func withoutNulls(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, e := range m {
		if e != nil {
			out[k] = withoutNulls(e)
		}
	}
	return out
}

// valueChecks are the settings whose values mean more than their schema type
// says, checked where the value is accepted so a value nothing can use is
// refused naming the entry, rather than stored and failing every later use.
var valueChecks = map[string]func(any) error{
	// The metric lane folds a day into a block 48 hours after it starts, so a
	// window under 3 days folds nothing (#2144): refused where it loads.
	"retention.metric_days": func(v any) error {
		n, ok := v.(float64)
		if !ok || n >= MetricMinDays {
			return nil // the schema check above already refused a non-number
		}
		return &safeError{fmt.Sprintf("the metric lane's window of %v days is under the %d-day minimum (a day folds into blocks 48 hours after it starts)", n, MetricMinDays)}
	},
	// The egress allow list (#618): every entry a CIDR, an address or a host
	// name, parsed by the primitive that reads it.
	"notification.egress_allow": func(v any) error {
		list, ok := v.([]any)
		if !ok {
			return nil // the schema check above already refused a non-list
		}
		entries := make([]string, 0, len(list))
		for _, e := range list {
			s, _ := e.(string)
			entries = append(entries, s)
		}
		_, err := egress.ParsePolicy(entries)
		return err
	},
	// A plan limit's utilization ceilings (#3281) name measured queues and are
	// above zero: a ceiling of 0 would refuse every write that loads the queue.
	"capacity.plan_limit": func(v any) error {
		pl, _ := v.(map[string]any)
		ceilings, _ := pl["max_utilization"].(map[string]any)
		for name, c := range ceilings {
			known := false
			for _, q := range capacity.Measured() {
				known = known || string(q) == name
			}
			if !known {
				return fmt.Errorf("max_utilization names %q, which is not a measured queue", name)
			}
			// The outbox is measured but not forecast yet (#3411): a
			// ceiling on it could never refuse a write.
			if name == string(capacity.QueueOutbox) {
				return &safeError{"max_utilization cannot name outbox: it has no forecast yet, so a ceiling on it would refuse nothing"}
			}
			if n, ok := c.(float64); !ok || n <= 0 {
				return &safeError{fmt.Sprintf("max_utilization for %s must be above 0", name)}
			}
		}
		return nil
	},
	// A per-tool agent override (#2088) is one of the three policies.
	"agent.tools": func(v any) error {
		tools, _ := v.(map[string]any)
		for tool, p := range tools {
			switch p {
			case AgentAlways, AgentAsk, AgentNever:
			default:
				return fmt.Errorf("tool %s: policy must be always, ask or never", tool)
			}
		}
		return nil
	},
}

// MetricMinDays is the shortest metric window that folds (#2144): a day folds
// 48 hours after it starts, so a window of N days leaves N-2 days to fold.
const MetricMinDays = 3

// safeError is a check's error whose text holds only the operator's number.
type safeError struct{ msg string }

func (e *safeError) Error() string { return e.msg }
