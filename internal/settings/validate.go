package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/egress"
)

// ErrUnknownNamespace is returned when a write targets a namespace not in the
// Settings struct. The API maps it to 404.
var ErrUnknownNamespace = errors.New("settings: unknown namespace")

// FieldError is a per-field validation failure (an unknown key, or a value that
// fails the field's schema). The API maps it to 422.
type FieldError struct {
	Namespace string
	Key       string
	// Message goes back to the API caller who sent the value, and may quote it.
	Message string
	// Plain says the same with no value in it, for the server's start: a value
	// in the settings file or the environment may be a secret.
	Plain string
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
// *FieldError, the first by key.
func Validate(namespace string, patch map[string]any) error {
	if _, ok := namespaceType[namespace]; !ok {
		return ErrUnknownNamespace
	}
	if bad := problems(namespace, patch); len(bad) > 0 {
		return bad[0]
	}
	return nil
}

// problems is Validate's check, every failure rather than the first, ordered by
// key. The namespace must be one of Settings'. The API's saves, the settings
// file and the environment all go through it.
func problems(namespace string, patch map[string]any) []*FieldError {
	schema := huma.SchemaFromType(reg, namespaceType[namespace])
	var out []*FieldError
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		val := patch[key]
		if val == nil {
			continue // null = delete
		}
		val = withoutNulls(val)
		fail := func(message, plain string) {
			out = append(out, &FieldError{Namespace: namespace, Key: key, Message: message, Plain: plain})
		}
		prop, ok := schema.Properties[key]
		if !ok {
			fail("unknown setting", "there is no setting with this name")
			continue
		}
		res := &huma.ValidateResult{}
		path := namespace + "." + key
		huma.Validate(reg, prop, huma.NewPathBuffer([]byte(path), 0), huma.ModeWriteToServer, val, res)
		for _, err := range res.Errors {
			fail(err.Error(), schemaPlain(path, err))
		}
		if check, ok := valueChecks[path]; ok {
			for _, p := range check(val) {
				fail(p.message, p.plain)
			}
		}
	}
	return out
}

// schemaPlain is a schema failure without the value huma appends to it, led by
// where inside the setting it is when that is deeper than the setting itself.
func schemaPlain(path string, err error) string {
	var d *huma.ErrorDetail
	if !errors.As(err, &d) {
		return "is not a value this setting accepts"
	}
	inner := strings.TrimPrefix(strings.TrimPrefix(d.Location, path), ".")
	if inner == "" {
		return d.Message
	}
	return printableName(inner) + ": " + d.Message
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,64}$`)

// printableName is a name the operator typed, safe to print. Anything that is
// not shaped like a name may be a value that landed where a name goes
// (key_secret:abc with no space is one name to YAML), so it is cut at the
// first colon, or left out.
func printableName(s string) string {
	s, _, _ = strings.Cut(s, ":")
	if !plainName.MatchString(s) {
		return "(a name not shown)"
	}
	return s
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

// problem is one failure of a value check, in FieldError's two wordings.
type problem struct{ message, plain string }

// said is a problem whose message holds no secret, so both wordings are one.
func said(format string, args ...any) problem {
	m := fmt.Sprintf(format, args...)
	return problem{m, m}
}

// valueChecks are the settings whose values mean more than their schema type
// says, checked where the value is accepted so a value nothing can use is
// refused naming the entry, rather than stored and failing every later use.
// A check reports every failure, and leaves a wrong type to the schema.
var valueChecks = map[string]func(any) []problem{
	// The metric lane folds a day into a block 48 hours after it starts, so a
	// window under 3 days folds nothing (#2144): refused where it loads.
	"retention.metric_days": func(v any) []problem {
		n, ok := v.(float64)
		// Under 1 the schema has already refused it.
		if !ok || n < 1 || n >= MetricMinDays {
			return nil
		}
		return []problem{said("the metric lane's window of %v days is under the %d-day minimum (a day folds into blocks 48 hours after it starts)", n, MetricMinDays)}
	},
	// The egress allow list (#618): every entry a CIDR, an address or a host
	// name, parsed by the primitive that reads it.
	"notification.egress_allow": func(v any) []problem {
		list, _ := v.([]any)
		var out []problem
		for i, e := range list {
			s, _ := e.(string)
			if _, err := egress.ParsePolicy([]string{s}); err != nil {
				out = append(out, problem{err.Error(), fmt.Sprintf("entry %d is not a CIDR, an address or a host name", i+1)})
			}
		}
		return out
	},
	// A plan limit's utilization ceilings (#3281) name measured queues and are
	// above zero: a ceiling of 0 would refuse every write that loads the queue.
	"capacity.plan_limit": func(v any) []problem {
		// Decoded as the server will read it, which takes a field's name in
		// any capitals.
		var pl struct {
			MaxUtilization map[string]any `json:"max_utilization"`
		}
		if b, err := json.Marshal(v); err == nil {
			_ = json.Unmarshal(b, &pl) // the schema reports a wrong type
		}
		ceilings := pl.MaxUtilization
		var out []problem
		for _, name := range slices.Sorted(maps.Keys(ceilings)) {
			known := false
			for _, q := range capacity.Measured() {
				known = known || string(q) == name
			}
			switch n, ok := ceilings[name].(float64); {
			case !known:
				out = append(out, problem{
					fmt.Sprintf("max_utilization names %q, which is not a measured queue", name),
					fmt.Sprintf("max_utilization names %q, which is not a measured queue", printableName(name)),
				})
			// The outbox is measured but not forecast yet (#3411): a
			// ceiling on it could never refuse a write.
			case name == string(capacity.QueueOutbox):
				out = append(out, said("max_utilization cannot name outbox: it has no forecast yet, so a ceiling on it would refuse nothing"))
			case ok && n <= 0:
				out = append(out, said("max_utilization for %s must be above 0", name))
			}
		}
		return out
	},
	// A per-tool agent override (#2088) is one of the three policies.
	"agent.tools": func(v any) []problem {
		tools, _ := v.(map[string]any)
		var out []problem
		for _, tool := range slices.Sorted(maps.Keys(tools)) {
			switch p := tools[tool].(type) {
			case string:
				if p != AgentAlways && p != AgentAsk && p != AgentNever {
					out = append(out, problem{
						fmt.Sprintf("tool %s: policy must be always, ask or never", tool),
						fmt.Sprintf("tool %s: policy must be always, ask or never", printableName(tool)),
					})
				}
			}
		}
		return out
	},
}

// MetricMinDays is the shortest metric window that folds (#2144): a day folds
// 48 hours after it starts, so a window of N days leaves N-2 days to fold.
const MetricMinDays = 3
