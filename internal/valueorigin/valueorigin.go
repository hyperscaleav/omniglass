// Package valueorigin says where a value the console shows came from: an
// operator declared it, a calc rule derived it, a driver's poll read it, a
// listener heard it, a sender pushed it, or an observing component's poll read it and fanned
// it out to its owner (#2864, ADR-1282, ADR-2877). It is the one place the
// answer is worked out, so every read that returns a value (metric, property,
// instance, event) carries the same Origin and the console renders it rather
// than re-deriving it from a source string.
//
// The package is pure: the Storage Gateway loads the endpoints and observing components an
// owner's values name (Lookup) and this package reads the driver specs among
// them, so the poll or listener that emits a key is a fact of the catalog, not
// a guess. A sample stamps its observer (its source), not the function that
// produced it, so when several functions of one driver emit the same key every
// one of them is named.
package valueorigin

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Kind is how a value came to be.
type Kind string

const (
	// Declared: an operator set it; nothing observed it.
	KindDeclared Kind = "declared"
	// KindDefault: nothing has reported it, so the contract's default stands in.
	KindDefault Kind = "default"
	// Calc: a calc rule derived it.
	KindCalc Kind = "calculated"
	// Polled: a driver's poll read it.
	KindPolled Kind = "polled"
	// Listened: a driver's listener heard it (a push transport or a webhook).
	KindListened Kind = "listened"
	// Collected: an endpoint of the owner observed it, but no function of its
	// driver declares the key (a probe-less collector, a driver since edited).
	KindCollected Kind = "collected"
	// Pushed: a sender wrote it to the telemetry push API.
	KindPushed Kind = "pushed"
	// Probed: an outpost reported it itself (a probe, a session's own events).
	KindProbed Kind = "probed"
	// Platform: the Omniglass process wrote it.
	KindPlatform Kind = "platform"
	// Derived: an event rule derived the occurrence.
	KindDerived Kind = "derived"
	// Commanded: a command caused the occurrence.
	KindCommanded Kind = "commanded"
	// Scheduled: a schedule raised the occurrence.
	KindScheduled Kind = "scheduled"
	// Seeded: a demo or training scene wrote it; no device observed it.
	KindSeeded Kind = "seeded"
)

// seedSources are the names the seeders stamp on the telemetry they write. They
// are tool names, not facts an operator should read: a value carrying one reads
// as seeded by the scene, never by the tool (#2864).
var seedSources = []string{"devseed", "devseed-breadth", "training-scene"}

// seedScene is the scene a seeded value reads as seeded by.
const seedScene = "the training scene"

// Kinds lists every kind, for the API's enum.
func Kinds() []Kind {
	return []Kind{KindDeclared, KindDefault, KindCalc, KindPolled, KindListened, KindCollected, KindPushed, KindProbed, KindPlatform, KindDerived, KindCommanded, KindScheduled, KindSeeded}
}

// Origin is where one value came from. The zero value says nothing.
type Origin struct {
	Kind         Kind
	Driver       string   // the driver of the endpoint that read it
	Polls        []string // every poll of that driver that emits the key
	Listeners    []string // every listener of that driver that emits the key
	Endpoint     string   // the endpoint that observed it
	ObservedBy   string   // the observing component it was fanned out through
	ObservedByID string   // its uuid; internal, for the caller's scope check
	// ObservedByLabel is its label, what the sentences and the console read
	// in place of the name when it has one (#3739). Set by the API layer.
	ObservedByLabel string
	Sender          string // a push's own name for itself
	Rule            string // the calc rule or event rule
	RuleID          string
	// Restricted marks an origin whose observing component the caller cannot read: the
	// observing component is named and nothing of its driver or endpoint is.
	Restricted bool
	// Star is the key's place in the producing driver's stars, from 1 (#3069);
	// 0 when that driver does not star it. It is what puts a value At a
	// glance: the driver that read the value decides, wherever the value
	// landed (an observing component's star shows on the owner it fanned out to).
	Star int
	// Every is how often the producing driver polls the key: its shortest
	// poll schedule that emits it, 0 when no scheduled poll does. A value is
	// read as stale against it.
	Every time.Duration
}

// Declared is the origin of an operator's declared value.
func Declared() Origin { return Origin{Kind: KindDeclared} }

// Default is the origin of a contract default standing in for a value.
func Default() Origin { return Origin{Kind: KindDefault} }

// Calculated is the origin of a calc rule's output, by the name it was written under.
func Calculated(rule, ruleID string) Origin {
	return Origin{Kind: KindCalc, Rule: rule, RuleID: ruleID}
}

// DerivedByRule is the origin of an occurrence an event rule derived.
func DerivedByRule(rule, ruleID string) Origin {
	return Origin{Kind: KindDerived, Rule: rule, RuleID: ruleID}
}

// OfKind is the origin of a kind that names nothing more (commanded, scheduled).
func OfKind(k Kind) Origin { return Origin{Kind: k} }

// Endpoint is one endpoint of a component with its driver, as the lookup holds it.
type Endpoint struct {
	Name      string
	Transport string
	Driver    string
	Spec      *driver.Spec
}

// Observer is a component whose endpoints read values it fans out to others.
type Observer struct {
	ID        string
	Name      string
	Endpoints map[string]Endpoint
}

// Lookup is what an owner's observed values can name: its own endpoints, and
// the observing components that fan values out to it, each with its endpoints.
type Lookup struct {
	Endpoints map[string]Endpoint
	Observers map[string]Observer
	// Transports are the names an endpoint can take (an endpoint is named by
	// its transport): a source naming one is an endpoint's, even one since
	// deleted, and never a push sender's own name.
	Transports []string
}

// emitting returns the polls and listeners of the endpoint's driver that emit key.
func (e Endpoint) emitting(key string) (polls, listeners []string) {
	if e.Spec == nil {
		return nil, nil
	}
	has := func(emits []driver.Emit) bool {
		for _, em := range emits {
			name := em.Name
			if base, _, err := driver.SplitEmitName(name); err == nil {
				name = base
			}
			if name == key {
				return true
			}
		}
		return false
	}
	for _, p := range e.Spec.Polls {
		if has(p.Emits) {
			polls = append(polls, p.Name)
		}
	}
	for _, l := range e.Spec.Listeners {
		if has(l.Emits) {
			listeners = append(listeners, l.Name)
		}
	}
	return polls, listeners
}

// star is the key's place in the driver's stars, from 1; 0 when unstarred.
func (e Endpoint) star(key string) int {
	if e.Spec == nil {
		return 0
	}
	return slices.Index(e.Spec.Stars, key) + 1
}

// every is the shortest schedule among the named polls, 0 when none has one.
func (e Endpoint) every(polls []string) time.Duration {
	var d time.Duration
	if e.Spec == nil {
		return 0
	}
	for _, p := range e.Spec.Polls {
		if !slices.Contains(polls, p.Name) {
			continue
		}
		if iv := p.Schedule.Interval(); iv > 0 && (d == 0 || iv < d) {
			d = iv
		}
	}
	return d
}

// Observed is the origin of a value some observer saw. source is the sample's
// source as a read renders it (an endpoint of the owner, `<component>/<endpoint>`
// for a fanned value, a push sender's own name, or empty), instance the
// sample's instance (a probe key's is the endpoint probed), and class the key's
// writer class.
func (l Lookup) Observed(key, source, instance string, class writerclass.Class) Origin {
	if l.seeded(source) {
		return Origin{Kind: KindSeeded}
	}
	switch class {
	case writerclass.OutpostProbe:
		ep := source
		if ep == "" {
			ep = instance
		}
		return Origin{Kind: KindProbed, Endpoint: ep}
	case writerclass.Platform:
		return Origin{Kind: KindPlatform}
	}
	if source == "" {
		return Origin{Kind: KindPushed}
	}
	if name, epName, ok := strings.Cut(source, "/"); ok {
		c, found := l.Observers[name]
		if !found {
			return Origin{Kind: KindCollected, ObservedBy: name, Endpoint: epName}
		}
		if _, isEndpoint := c.Endpoints[epName]; !isEndpoint && !slices.Contains(l.Transports, epName) {
			// No endpoint read it: the component pushed it, as a record about
			// this owner (#3633). It is still the component it came through.
			return Origin{Kind: KindPushed, Sender: name, ObservedBy: name, ObservedByID: c.ID}
		}
		return c.endpointOrigin(key, epName)
	}
	if ep, ok := l.Endpoints[source]; ok {
		return endpointOrigin(ep, key)
	}
	if slices.Contains(l.Transports, source) {
		return Origin{Kind: KindCollected, Endpoint: source}
	}
	return Origin{Kind: KindPushed, Sender: source}
}

// seeded reports whether a source is a seeder's name. An endpoint of the owner
// or a transport name that happens to match is that endpoint's, never the seed's.
func (l Lookup) seeded(source string) bool {
	if !slices.Contains(seedSources, source) {
		return false
	}
	if _, ok := l.Endpoints[source]; ok {
		return false
	}
	return !slices.Contains(l.Transports, source)
}

func (c Observer) endpointOrigin(key, epName string) Origin {
	o := Origin{Kind: KindCollected, ObservedBy: c.Name, ObservedByID: c.ID, Endpoint: epName}
	if ep, ok := c.Endpoints[epName]; ok {
		o = endpointOrigin(ep, key)
		o.ObservedBy, o.ObservedByID = c.Name, c.ID
	}
	return o
}

func endpointOrigin(ep Endpoint, key string) Origin {
	polls, listeners := ep.emitting(key)
	o := Origin{Kind: KindCollected, Driver: ep.Driver, Endpoint: ep.Name, Polls: polls, Listeners: listeners, Star: ep.star(key), Every: ep.every(polls)}
	switch {
	case len(polls) > 0:
		o.Kind = KindPolled
	case len(listeners) > 0:
		o.Kind = KindListened
	}
	return o
}

// Restrict is the origin as a caller who cannot read its observing component sees it: the
// observing component's name stays (a source names it anyway) and its driver, endpoint and
// functions go.
func (o Origin) Restrict() Origin {
	if o.ObservedBy == "" {
		return o
	}
	// The star stays (it only selects a value the caller may read); the
	// cadence goes with the driver it would describe.
	return Origin{Kind: o.Kind, ObservedBy: o.ObservedBy, ObservedByLabel: o.ObservedByLabel, Sender: o.Sender, Restricted: true, Star: o.Star}
}

// observer is how a sentence names the observing component: its label when it
// has one, else its name.
func (o Origin) observer() string {
	if o.ObservedByLabel != "" {
		return o.ObservedByLabel
	}
	return o.ObservedBy
}

// pusher is how a pushed value's sentences name who sent it: the service it
// came through by its label when it has one (the console links that), else the
// sender's own name.
func (o Origin) pusher() string {
	if o.ObservedBy != "" {
		return o.observer()
	}
	return o.Sender
}

// poss is a name's possessive: an apostrophe after an s, else 's.
func poss(n string) string {
	if strings.HasSuffix(n, "s") {
		return n + "'"
	}
	return n + "'s"
}

func names(ns []string) string {
	switch len(ns) {
	case 0:
		return ""
	case 1:
		return ns[0]
	}
	return strings.Join(ns[:len(ns)-1], ", ") + " and " + ns[len(ns)-1]
}

func plural(ns []string, word string) string {
	if len(ns) > 1 {
		return word + "s"
	}
	return word
}

// maxNamed is how many functions the compact label names before it counts them:
// a key several listeners emit (a call state) would otherwise fill the line, and
// the sentence beside it names every one.
const maxNamed = 2

func functionsLabel(ns []string, word string) string {
	if len(ns) > maxNamed {
		return strconv.Itoa(len(ns)) + " " + word + "s"
	}
	return plural(ns, word) + " " + strings.Join(ns, ", ")
}

// Label is the compact line a value carries: "ucc-rooms, poll rooms, via
// Meeting Platform".
func (o Origin) Label() string {
	switch o.Kind {
	case KindDeclared:
		return "declared"
	case KindDefault:
		return "contract default"
	case KindCalc:
		return "calc rule " + o.Rule
	case KindDerived:
		return "event rule " + o.Rule
	case KindCommanded:
		return "command"
	case KindScheduled:
		return "schedule"
	case KindSeeded:
		return "seeded by " + seedScene
	case KindPlatform:
		return "platform"
	case KindProbed:
		if o.Endpoint != "" {
			return "outpost, " + o.Endpoint
		}
		return "outpost"
	case KindPushed:
		if o.Sender != "" {
			return "pushed by " + o.pusher()
		}
		return "pushed"
	}
	var parts []string
	if o.Driver != "" {
		parts = append(parts, o.Driver)
	}
	if len(o.Polls) > 0 {
		parts = append(parts, functionsLabel(o.Polls, "poll"))
	}
	if len(o.Listeners) > 0 {
		parts = append(parts, functionsLabel(o.Listeners, "listener"))
	}
	if len(parts) == 0 && o.Endpoint != "" {
		parts = append(parts, o.Endpoint)
	}
	if o.ObservedBy != "" {
		parts = append(parts, "observed by "+o.observer())
	}
	return strings.Join(parts, ", ")
}

// Summary is the one sentence that says what collection did to produce the
// value, the teaching line the console shows beside the compact label.
func (o Origin) Summary() string {
	switch o.Kind {
	case KindDeclared:
		return "Declared by an operator, not observed."
	case KindDefault:
		return "The contract default: nothing has reported this value yet."
	case KindCalc:
		return "Calculated by calc rule " + o.Rule + "."
	case KindDerived:
		return "Derived by event rule " + o.Rule + "."
	case KindCommanded:
		return "Caused by a command sent to the device."
	case KindScheduled:
		return "Raised by a schedule."
	case KindSeeded:
		return "Seeded by " + seedScene + ", not observed by a device."
	case KindPlatform:
		return "Written by Omniglass itself."
	case KindProbed:
		if o.Endpoint != "" {
			return "Reported by the outpost itself over " + o.Endpoint + ", not by a driver's function."
		}
		return "Reported by an outpost itself, not by a driver's function."
	case KindPushed:
		if o.Sender != "" {
			return "Pushed to the API by " + o.pusher() + "."
		}
		return "Pushed to the API."
	}
	if o.Restricted {
		return "Observed by " + o.observer() + ", a component outside your scope."
	}
	var how string
	switch {
	case len(o.Polls) > 0:
		how = "Read by " + poss(o.Driver) + " " + names(o.Polls) + " " + plural(o.Polls, "poll")
	case len(o.Listeners) > 0:
		how = "Heard by " + poss(o.Driver) + " " + names(o.Listeners) + " " + plural(o.Listeners, "listener")
	default:
		how = "Collected by " + o.Endpoint
		if o.ObservedBy != "" {
			return how + ", observed by " + o.observer() + "."
		}
		return how + "."
	}
	if o.ObservedBy != "" {
		return how + ", observed by " + o.observer() + "."
	}
	return how + " over " + o.Endpoint + "."
}
