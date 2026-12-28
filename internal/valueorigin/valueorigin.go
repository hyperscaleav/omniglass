// Package valueorigin says where a value the console shows came from: an
// operator declared it, a calc rule derived it, a driver's poll read it, a
// listener heard it, a sender pushed it, or the poll of a component that
// manages or schedules its owner read it and fanned it out (#2864, ADR-1282,
// ADR-2877). It is the one place the
// answer is worked out, so every read that returns a value (metric, property,
// instance, event) carries the same Origin and the console renders it rather
// than re-deriving it from a source string.
//
// The package is pure: the Storage Gateway loads the endpoints and upstream
// components an owner's values name, and how each relates to the owner (Lookup) and this package reads the driver specs among
// them, so the poll or listener that emits a key is a fact of the catalog, not
// a guess. A sample stamps its observer (its source), not the function that
// produced it, so when several functions of one driver emit the same key every
// one of them is named.
package valueorigin

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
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
	// ByHand: a person did it (raised or cleared an alarm), and the occurrence
	// says who.
	KindByHand Kind = "by-hand"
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
	return []Kind{KindDeclared, KindDefault, KindCalc, KindPolled, KindListened, KindCollected, KindPushed, KindProbed, KindPlatform, KindDerived, KindCommanded, KindByHand, KindScheduled, KindSeeded}
}

// Origin is where one value came from. The zero value says nothing.
type Origin struct {
	Kind      Kind
	Driver    string   // the driver of the endpoint that read it
	Polls     []string // every poll of that driver that emits the key
	Listeners []string // every listener of that driver that emits the key
	Endpoint  string   // the endpoint that observed it
	// Upstream is the component the value came through (a service that
	// manages or schedules the owner), by its label, else its name: what the
	// sentences read. UpstreamName and UpstreamLabel are its name and label
	// apart, for the API's link (#3739).
	Upstream      string
	UpstreamName  string
	UpstreamLabel string
	UpstreamID    string // its uuid; the API keeps it only for a caller who can read it
	// Through is the type of the relationship the value came through
	// (manages, schedules): the word the value says it by (#3633).
	Through string
	Sender  string // a push's own name for itself
	Rule    string // the calc rule or event rule
	RuleID  string
	// Restricted marks an origin whose upstream component the caller cannot
	// read: that component is named and nothing of its driver or endpoint is.
	Restricted bool
	// Star is the key's place in the producing driver's stars, from 1 (#3069);
	// 0 when that driver does not star it. It is what puts a value At a
	// glance: the driver that read the value decides, wherever the value
	// landed (a managing component's star shows on the owner it fanned out to).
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

// Manager is a component whose endpoints read values it fans out to others.
type Manager struct {
	ID    string
	Name  string
	Label string
	// Through is the type of its relationship to the owner the lookup is
	// for (manages, schedules).
	Through   string
	Endpoints map[string]Endpoint
}

// shown is how a value names the component: its label, else its name.
func (c Manager) shown() string {
	if c.Label != "" {
		return c.Label
	}
	return c.Name
}

// Lookup is what an owner's observed values can name: its own endpoints, and
// the managing components that fan values out to it, each with its endpoints.
type Lookup struct {
	Endpoints map[string]Endpoint
	Managers  map[string]Manager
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

// IdentityPlace is where a key sits among the lists of what identifies a
// component (#4039): whose list, and its place in it, from 1. The zero place is
// a key no list names.
type IdentityPlace struct {
	// Upstream is true for the list of a component that reports on this one: its
	// keys come after the component's own.
	Upstream bool
	// By orders the lists: the driver's name for the component's own, the
	// reporting component's name for another's, which every reader may see.
	By string
	At int
	// InsteadOf is the key this one stands in for: it counts only when that one
	// has no value (driver.DefaultIdentity).
	InsteadOf string
}

// Listed is whether any list names the key.
func (p IdentityPlace) Listed() bool { return p.At > 0 }

// Compare orders two listed places as a page reads them.
func (p IdentityPlace) Compare(q IdentityPlace) int {
	if p.Upstream != q.Upstream {
		if p.Upstream {
			return 1
		}
		return -1
	}
	return cmp.Or(cmp.Compare(p.By, q.By), cmp.Compare(p.At, q.At))
}

// IdentityPlace is where a key sits in what identifies the owner: in the lists
// of its own drivers, else in the default when none of them lists any (or it has
// no driver); then in the lists of the components that report on it. It is a fact
// of the key, not of one value: a serial number someone typed is the driver's to
// place too. A reporting component's driver with no list says nothing here, since
// the default is already the owner's.
func (l Lookup) IdentityPlace(key string) IdentityPlace {
	var own, upstream IdentityPlace
	lists := false
	for _, ep := range l.Endpoints {
		lists = lists || ep.Spec.ListsIdentity()
		own = firstPlace(own, ep, key, IdentityPlace{By: ep.Driver})
	}
	for _, m := range l.Managers {
		for _, ep := range m.Endpoints {
			upstream = firstPlace(upstream, ep, key, IdentityPlace{Upstream: true, By: m.Name})
		}
	}
	if !lists {
		for i, d := range driver.DefaultIdentity {
			if d.Key == key {
				own = IdentityPlace{At: i + 1, InsteadOf: d.InsteadOf}
			}
		}
	}
	// A key the default holds only as a stand-in, and a reporting component
	// lists outright, is listed outright.
	if own.Listed() && (own.InsteadOf == "" || !upstream.Listed()) {
		return own
	}
	return upstream
}

// firstPlace is the earlier of best and the key's place in the endpoint's list.
func firstPlace(best IdentityPlace, ep Endpoint, key string, p IdentityPlace) IdentityPlace {
	if ep.Spec == nil {
		return best
	}
	p.At = slices.Index(ep.Spec.Identity, key) + 1
	if p.Listed() && (!best.Listed() || p.Compare(best) < 0) {
		return p
	}
	return best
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
		c, found := l.Managers[name]
		if !found {
			return Origin{Kind: KindCollected, Upstream: name, Endpoint: epName}
		}
		if _, isEndpoint := c.Endpoints[epName]; !isEndpoint && !slices.Contains(l.Transports, epName) {
			// No endpoint read it: the component pushed it, as a record about
			// this owner (#3633). It is still the component it came through.
			o := Origin{Kind: KindPushed, Sender: name}
			c.stamp(&o)
			return o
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

func (c Manager) endpointOrigin(key, epName string) Origin {
	o := Origin{Kind: KindCollected, Endpoint: epName}
	if ep, ok := c.Endpoints[epName]; ok {
		o = endpointOrigin(ep, key)
	}
	c.stamp(&o)
	return o
}

// stamp names the component on an origin that came through it.
func (c Manager) stamp(o *Origin) {
	o.Upstream, o.UpstreamName, o.UpstreamLabel, o.UpstreamID, o.Through = c.shown(), c.Name, c.Label, c.ID, c.Through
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

// Restrict is the origin as a caller who cannot read its upstream component
// sees it: the component's name and the word for how it relates stay (a
// source names it anyway, ADR-3869) and its driver, endpoint and functions go.
func (o Origin) Restrict() Origin {
	if o.Upstream == "" {
		return o
	}
	// The star stays (it only selects a value the caller may read); the
	// cadence goes with the driver it would describe.
	return Origin{Kind: o.Kind, Upstream: o.Upstream, UpstreamName: o.UpstreamName, UpstreamLabel: o.UpstreamLabel, Through: o.Through, Sender: o.Sender, Restricted: true, Star: o.Star}
}

// throughWords is how a value says the component it came through relates to
// its owner: the relationship type's downstream verb ("managed by",
// "scheduled by"). A value whose relationship is not known says managed by,
// the only type that routed values before schedules (#3633).
func (o Origin) throughWords() string {
	if t, ok := relationship.ByName(o.Through); ok && t.DownstreamVerb != "" {
		return t.DownstreamVerb
	}
	return "managed by"
}

// throughSentence is throughWords opening a sentence.
func (o Origin) throughSentence() string {
	w := o.throughWords()
	return strings.ToUpper(w[:1]) + w[1:]
}

// pusher is how a pushed value's sentences name who sent it: the component it
// came through by its label when it has one (the console links that), else the
// sender's own name (#3739).
func (o Origin) pusher() string {
	if o.Upstream != "" {
		return o.Upstream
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

// Label is the compact line a value carries: "ucc-rooms, poll rooms, managed
// by Meeting Platform".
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
	case KindByHand:
		return "by hand"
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
	if o.Upstream != "" {
		parts = append(parts, o.throughWords()+" "+o.Upstream)
	}
	return strings.Join(parts, ", ")
}

// Summary is the one sentence that says what collection did to produce the
// value, the teaching line the console shows beside the compact label.
func (o Origin) Summary() string {
	switch o.Kind {
	case KindDeclared:
		return "Declared by an operator."
	case KindDefault:
		return "The contract default."
	case KindCalc:
		return "Calculated by calc rule " + o.Rule + "."
	case KindDerived:
		return "Derived by event rule " + o.Rule + "."
	case KindCommanded:
		return "Caused by a command sent to the device."
	case KindByHand:
		return "Done by a person."
	case KindScheduled:
		return "Raised by a schedule."
	case KindSeeded:
		return "Seeded by " + seedScene + "."
	case KindPlatform:
		return "Written by Omniglass itself."
	case KindProbed:
		if o.Endpoint != "" {
			return "Reported by the outpost itself over " + o.Endpoint + "."
		}
		return "Reported by an outpost itself."
	case KindPushed:
		if o.Sender != "" {
			return "Pushed to the API by " + o.pusher() + "."
		}
		return "Pushed to the API."
	}
	if o.Restricted {
		return o.throughSentence() + " " + o.Upstream + "."
	}
	var how string
	switch {
	case len(o.Polls) > 0:
		how = "Read by " + poss(o.Driver) + " " + names(o.Polls) + " " + plural(o.Polls, "poll")
	case len(o.Listeners) > 0:
		how = "Heard by " + poss(o.Driver) + " " + names(o.Listeners) + " " + plural(o.Listeners, "listener")
	default:
		how = "Collected by " + o.Endpoint
		if o.Upstream != "" {
			return how + ". " + o.throughSentence() + " " + o.Upstream + "."
		}
		return how + "."
	}
	if o.Upstream != "" {
		return how + ". " + o.throughSentence() + " " + o.Upstream + "."
	}
	return how + " over " + o.Endpoint + "."
}
