package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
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
	// When Plain is about a typed name, it is pre, "a name here", say: a
	// reader of the file puts the line of the name at at in the middle.
	at       []string
	pre, say string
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
		fail := func(p problem) {
			e := &FieldError{Namespace: namespace, Key: key, Message: p.message, Plain: p.pre + p.say, at: p.at, pre: p.pre, say: p.say}
			if p.at != nil {
				e.Plain = p.pre + place(0) + p.say
			}
			out = append(out, e)
		}
		prop, ok := schema.Properties[key]
		if !ok {
			fail(problem{message: "unknown setting", say: "there is no setting with this name"})
			continue
		}
		res := &huma.ValidateResult{}
		path := namespace + "." + key
		huma.Validate(reg, prop, huma.NewPathBuffer([]byte(path), 0), huma.ModeWriteToServer, val, res)
		for _, err := range res.Errors {
			field, _ := childType(namespaceType[namespace], key)
			fail(schemaProblem(path, err, field))
		}
		if check, ok := valueChecks[path]; ok {
			for _, p := range check(val) {
				fail(p)
			}
		}
	}
	return out
}

// schemaProblem is a schema failure without the value huma appends to it, led
// by where inside the setting it is when that is deeper than the setting
// itself. t is the setting's type.
func schemaProblem(path string, err error, t reflect.Type) problem {
	var d *huma.ErrorDetail
	if !errors.As(err, &d) {
		return problem{message: err.Error(), say: "is not a value this setting accepts"}
	}
	p := problem{message: err.Error(), say: d.Message}
	inner := strings.TrimPrefix(strings.TrimPrefix(d.Location, path), ".")
	if inner == "" {
		return p
	}
	segments := strings.Split(inner, ".")
	var own []string
	for i, segment := range segments {
		name, index, indexed := strings.Cut(segment, "[")
		if name == "" && t != nil && t.Kind() == reflect.Slice && listIndex.MatchString(index) {
			own = append(own, segment)
			t = t.Elem()
			continue
		}
		child, field := childType(t, name)
		if field == "" || indexed {
			// A typed name: walk on to the type that holds the failing one.
			for _, under := range segments[i : len(segments)-1] {
				t, _ = childType(t, under)
			}
			p.at = segments[i:]
			p.say = ": " + d.Message
			if d.Message == "unexpected property" {
				p.say = " is not a setting here" + didYouMean(segments[len(segments)-1], fieldNames(t))
			}
			break
		}
		own = append(own, field)
		t = child
	}
	if len(own) > 0 {
		p.pre = strings.Join(own, ".") + ": "
		// The line lookup takes the path from the setting down.
		if p.at != nil {
			p.at = segments
		}
	}
	return p
}

// listIndex is what follows the [ of a list entry's place.
var listIndex = regexp.MustCompile(`^\d+\]$`)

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

// problem is one failure of a value, in FieldError's two wordings: the
// caller's message, and the start-up one as pre and say around at.
type problem struct {
	message  string
	at       []string
	pre, say string
}

// said is a problem whose message holds no typed text, so both wordings are one.
func said(format string, args ...any) problem {
	m := fmt.Sprintf(format, args...)
	return problem{message: m, say: m}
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
				out = append(out, problem{message: err.Error(), say: fmt.Sprintf("entry %d is not a CIDR, an address or a host name", i+1)})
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
				var queues []string
				for _, q := range capacity.Measured() {
					queues = append(queues, string(q))
				}
				// As the operator spelled the field, for the line.
				field := "max_utilization"
				if m, ok := v.(map[string]any); ok {
					for k := range m {
						if strings.EqualFold(k, field) {
							field = k
						}
					}
				}
				out = append(out, problem{
					message: fmt.Sprintf("max_utilization names %q, which is not a measured queue", name),
					at:      []string{field, name},
					pre:     "max_utilization: ",
					say:     " is not a measured queue" + didYouMean(name, queues),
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
						message: fmt.Sprintf("tool %s: policy must be always, ask or never", tool),
						at:      []string{tool},
						say:     ": a tool's policy must be always, ask or never",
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
