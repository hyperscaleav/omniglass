package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/tail"
)

// Topics on the watch (#2731): beside its bindings' rows, a stream carries a
// changed notice for each entity it names whose state a write moved (the
// tail's change lane). A notice is an invalidation, not the data: the client
// refetches through the typed route it already reads, so authorization,
// redaction and the response's shape stay on that route.

// viewMaxTopics bounds one watch's topics, as viewMaxBindings its bindings.
const viewMaxTopics = 32

// changeTopicEvery is the most often one stream names an entity topic: a
// burst of writes to one entity (an alarm storm) reaches the stream as at
// most one notice per window, so no page refetches in a loop.
const changeTopicEvery = 250 * time.Millisecond

// observedTopicEvery is the most often one stream says a topic's values were
// checked again (#4433): each notice costs the page a read, and a fast poll
// checks its values far more often than a person needs their age moved.
const observedTopicEvery = 30 * time.Second

// viewObservedEvent says property values of an entity were read again (#4433),
// changed or not. It carries no value and no time: the client reads them on their
// route, which decides what the caller sees.
type viewObservedEvent struct {
	Topic string `json:"topic" doc:"The topic as the watch named it, kind:ref"`
	Kind  string `json:"kind" doc:"The entity's kind: component or system"`
	ID    string `json:"id" doc:"The entity's uuid"`
}

// viewChangedEvent is a changed notice: the topic as the client named it, the
// entity it resolved to, the operation, and the tail sequence of the newest
// change it stands for.
type viewChangedEvent struct {
	Topic string `json:"topic" doc:"The topic as the watch named it, kind:ref"`
	Kind  string `json:"kind" doc:"The entity's kind: component, system or outpost"`
	ID    string `json:"id" doc:"The entity's uuid"`
	Op    string `json:"op" doc:"What happened to it: update (its state moved; refetch it)"`
	V     uint64 `json:"v" doc:"The tail sequence of the newest change this notice stands for"`
}

// viewGoneEvent names the topics the stream dropped at open because they no
// longer resolve for the caller (#2734): refetch what shows each once, its
// route answers why, and stop following it.
type viewGoneEvent struct {
	Topics []string `json:"topics" doc:"The topics, as the watch named them, that do not resolve for the caller: the entity is gone, its name is ambiguous, or it is out of scope, and the stream cannot say which. They are dropped from this stream and the rest stay live"`
}

// topicKinds are the kinds a topic may follow. An outpost topic (#3579) is
// noted when what the outpost collects changes (an endpoint created, deleted
// or moved onto or off it, a task re-derived), when a reach verdict on one of
// its endpoints moves, and when the outpost itself changes (enrolled, its
// label, location or tags, the release it reports). Never by a heartbeat or an
// endpoint's last-seen stamp.
var topicKinds = map[string]bool{"component": true, "system": true, "outpost": true}

// parseTopics splits a watch's topics (kind:ref, comma separated) and checks
// each names a kind a topic may follow. Refs resolve later, in scope.
func parseTopics(in string) ([][2]string, error) {
	if strings.TrimSpace(in) == "" {
		return nil, nil
	}
	parts := strings.Split(in, ",")
	if len(parts) > viewMaxTopics {
		return nil, fmt.Errorf("%d topics, at most %d", len(parts), viewMaxTopics)
	}
	out := make([][2]string, 0, len(parts))
	for i, p := range parts {
		kind, ref, ok := strings.Cut(strings.TrimSpace(p), ":")
		if !ok || ref == "" {
			return nil, fmt.Errorf("topic %d (%q) is not kind:ref", i, p)
		}
		if !topicKinds[kind] {
			return nil, fmt.Errorf("topic %d names kind %q, not one of component, system, outpost", i, kind)
		}
		out = append(out, [2]string{kind, ref})
	}
	return out, nil
}

// parseObserved splits the topics whose check times a watch follows: each one
// of its topics, a component or a system.
func parseObserved(in string, topics [][2]string) (map[string]bool, error) {
	asked, err := parseTopics(in)
	if err != nil {
		return nil, fmt.Errorf("observed: %w", err)
	}
	named := make(map[[2]string]bool, len(topics))
	for _, t := range topics {
		named[t] = true
	}
	out := make(map[string]bool, len(asked))
	for i, t := range asked {
		if !named[t] || t[0] == "outpost" {
			return nil, fmt.Errorf("observed %d (%s:%s) is not one of the watch's component or system topics", i, t[0], t[1])
		}
		out[t[0]+":"+t[1]] = true
	}
	return out, nil
}

// topicMatch is a stream's topics resolved: each entity (kind:uuid) the
// caller may read, and the spellings the client named it by.
type topicMatch struct {
	after   uint64
	byOwner map[string][]string
	// observed are the topics, as named, whose check times the stream follows.
	observed map[string]bool
	// members are the components (component:uuid) that are members of a
	// system whose check times the stream follows, each with that system's
	// topics: a system's At a glance shows its members' values.
	members map[string][]memberTopic
	// feeds are the PDUs and switches (component:uuid) that feed a followed
	// component, each with that component's topics.
	feeds map[string][]fedTopic
}

// followFeeders resolves which PDUs and switches each component topic also
// hears, since that is where its outlet's state and current are read (#3753).
// A notice from one names the topic and the fed component, never the feeder.
func (m *topicMatch) followFeeders(ctx context.Context, gw storage.Gateway) error {
	feeds := map[string][]fedTopic{}
	for owner, topics := range m.byOwner {
		kind, id, _ := strings.Cut(owner, ":")
		if kind != "component" {
			continue
		}
		feeders, err := gw.PowerFeeders(ctx, id)
		if err != nil {
			return fmt.Errorf("follow what feeds %s: %w", topics[0], err)
		}
		for _, feeder := range feeders {
			for _, topic := range topics {
				feeds["component:"+feeder] = append(feeds["component:"+feeder], fedTopic{topic: topic, component: id})
			}
		}
	}
	m.feeds = feeds
	return nil
}

// fedTopic is a component topic that also hears what feeds it.
type fedTopic struct{ topic, component string }

// memberTopic is a system topic a member's checks are reported under.
type memberTopic struct{ topic, system string }

// followMembers reads again which components' checks the stream reports under
// its observed system topics: the members At a glance would show this caller,
// those their component:read admits. A system gone or out of scope since the
// stream resolved it has none.
func (m *topicMatch) followMembers(ctx context.Context, a *authenticator, gw storage.Gateway) error {
	members := map[string][]memberTopic{}
	for owner, topics := range m.byOwner {
		kind, id, _ := strings.Cut(owner, ":")
		if kind != "system" {
			continue
		}
		for _, topic := range topics {
			if !m.observed[topic] {
				continue
			}
			ms, err := gw.ListMembers(ctx, id, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
			if errors.Is(err, storage.ErrSystemNotFound) {
				continue
			}
			if err != nil {
				return fmt.Errorf("follow the members of %s: %w", topic, err)
			}
			for _, member := range ms {
				key := "component:" + member.ComponentUUID
				members[key] = append(members[key], memberTopic{topic: topic, system: id})
			}
		}
	}
	m.members = members
	return nil
}

// watched are the uuids of the entities whose check times the stream follows.
// A topic that did not resolve has none.
func (m topicMatch) watched() []string {
	var out []string
	for owner := range m.members {
		_, id, _ := strings.Cut(owner, ":")
		out = append(out, id)
	}
	for owner, topics := range m.byOwner {
		if slices.ContainsFunc(topics, func(t string) bool { return m.observed[t] }) {
			_, id, _ := strings.Cut(owner, ":")
			out = append(out, id)
		}
	}
	for owner, fed := range m.feeds {
		if slices.ContainsFunc(fed, func(f fedTopic) bool { return m.observed[f.topic] }) {
			_, id, _ := strings.Cut(owner, ":")
			out = append(out, id)
		}
	}
	return out
}

// resolveTopics resolves each topic's entity inside the caller's read scope.
// Each needs <kind>:read on top of view:read. A topic that does not resolve
// (the entity is gone, its name now matches more than one, or it is out of
// the caller's scope, all the same answer) does not refuse the stream: it is
// dropped and named in gone, so one stale topic leaves the tab's others live
// (#2734). A stream never names an entity its caller cannot read, and a gone
// topic says nothing of whether it exists. The set is the topics named, never
// the caller's whole scope.
func resolveTopics(ctx context.Context, a *authenticator, gw storage.Gateway, topics [][2]string) (byOwner map[string][]string, gone []string, err error) {
	byOwner = map[string][]string{}
	for i, t := range topics {
		kind, ref := t[0], t[1]
		if !a.allows(ctx, kind, "read") {
			return nil, nil, huma.Error403Forbidden(fmt.Sprintf("topic %d follows a %s, which needs %s:read", i, kind, kind))
		}
		if kind == "outpost" {
			id, err := resolveOutpostTopic(ctx, a, gw, ref)
			if err != nil {
				return nil, nil, err
			}
			if id == "" {
				gone = append(gone, kind+":"+ref)
				continue
			}
			byOwner["outpost:"+id] = append(byOwner["outpost:"+id], kind+":"+ref)
			continue
		}
		ents, err := gw.ResolveViewEntities(ctx, storage.ViewBinding{Kind: kind, Refs: []string{ref},
			Read: a.scopeFor(ctx, kind, "read"), SystemRead: a.scopeFor(ctx, "system", "read")})
		if topicUnresolved(err) {
			gone = append(gone, kind+":"+ref)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, e := range ents {
			owner := kind + ":" + e.ID
			byOwner[owner] = append(byOwner[owner], kind+":"+ref)
		}
	}
	return byOwner, gone, nil
}

// resolveOutpostTopic resolves an outpost topic's name to the outpost's id in
// the caller's outpost read scope, which is all or nothing: an outpost is
// fleet-wide. Empty when it does not resolve: absent, out of scope, or not a
// name, all the one answer.
func resolveOutpostTopic(ctx context.Context, a *authenticator, gw storage.Gateway, ref string) (string, error) {
	n, err := gw.GetOutpost(ctx, ref, a.scopeFor(ctx, "outpost", "read"))
	switch {
	case err == nil:
		return n.UserID, nil
	case errors.Is(err, storage.ErrOutpostNotFound), errors.Is(err, storage.ErrOutpostForbidden),
		errors.Is(err, storage.ErrEntityNameIsUUID), errors.Is(err, storage.ErrInvalidEntityName):
		return "", nil
	}
	var address *storage.ErrAddressNotAccepted
	if errors.As(err, &address) {
		return "", nil
	}
	return "", err
}

// topicUnresolved reports whether err is a topic's ref no longer naming one
// entity in the caller's scope: absent or out of scope (the one non-disclosing
// sentinel), or a name now shared by several.
func topicUnresolved(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, storage.ErrViewEntityNotFound) {
		return true
	}
	var ambiguous *storage.ErrAmbiguousName
	var unresolved *storage.ErrUnresolvedRef
	return errors.As(err, &ambiguous) || errors.As(err, &unresolved)
}

// changes is every notice a run of commits carries for the stream's topics.
func (m topicMatch) changes(commits []tail.Commit, seqs []uint64) []viewChangedEvent {
	var out []viewChangedEvent
	for c, commit := range commits {
		if seqs[c] <= m.after {
			continue
		}
		for _, r := range commit.Rows {
			if r.Lane != tail.LaneChange || r.Key != tail.ChangeUpdate {
				continue
			}
			for _, topic := range m.byOwner[r.OwnerKind+":"+r.OwnerID] {
				out = append(out, viewChangedEvent{Topic: topic, Kind: r.OwnerKind, ID: r.OwnerID, Op: r.Key, V: seqs[c]})
			}
			for _, f := range m.feeds[r.OwnerKind+":"+r.OwnerID] {
				out = append(out, viewChangedEvent{Topic: f.topic, Kind: "component", ID: f.component, Op: r.Key, V: seqs[c]})
			}
		}
	}
	return out
}

// checks is every check-time notice a run of commits carries for the topics
// the stream follows them on.
func (m topicMatch) checks(commits []tail.Commit, seqs []uint64) []viewChangedEvent {
	var out []viewChangedEvent
	for c, commit := range commits {
		if seqs[c] <= m.after {
			continue
		}
		for _, r := range commit.Rows {
			if r.Lane != tail.LaneChange || r.Key != tail.ChangeObserved {
				continue
			}
			for _, topic := range m.byOwner[r.OwnerKind+":"+r.OwnerID] {
				if m.observed[topic] {
					out = append(out, viewChangedEvent{Topic: topic, Kind: r.OwnerKind, ID: r.OwnerID, Op: r.Key, V: seqs[c]})
				}
			}
			// A feeder's check names the fed component, never the feeder.
			for _, f := range m.feeds[r.OwnerKind+":"+r.OwnerID] {
				if m.observed[f.topic] {
					out = append(out, viewChangedEvent{Topic: f.topic, Kind: "component", ID: f.component, Op: r.Key, V: seqs[c]})
				}
			}
			// A member's check names its system, never the member.
			for _, s := range m.members[r.OwnerKind+":"+r.OwnerID] {
				out = append(out, viewChangedEvent{Topic: s.topic, Kind: "system", ID: s.system, Op: r.Key, V: seqs[c]})
			}
		}
	}
	return out
}

// changeCoalescer holds a stream to one notice per topic per window: a
// notice whose topic went out inside the window waits, folded into the
// newest one for its topic, until the window ends.
type changeCoalescer struct {
	every time.Duration
	last  map[string]time.Time
	held  map[string]viewChangedEvent
	order []string
}

func newChangeCoalescer(every time.Duration) *changeCoalescer {
	return &changeCoalescer{every: every, last: map[string]time.Time{}, held: map[string]viewChangedEvent{}}
}

// add takes a notice; it waits in the coalescer until due hands it out.
func (c *changeCoalescer) add(ev viewChangedEvent) {
	if _, ok := c.held[ev.Topic]; !ok {
		c.order = append(c.order, ev.Topic)
	}
	c.held[ev.Topic] = ev
}

// due hands out, in arrival order, every held notice whose topic's window
// has passed at now (all of them when force is set: the stream is ending),
// and starts each one's next window.
func (c *changeCoalescer) due(now time.Time, force bool) []viewChangedEvent {
	var out []viewChangedEvent
	keep := c.order[:0]
	for _, topic := range c.order {
		if last, ok := c.last[topic]; ok && !force && now.Sub(last) < c.every {
			keep = append(keep, topic)
			continue
		}
		out = append(out, c.held[topic])
		delete(c.held, topic)
		c.last[topic] = now
	}
	c.order = keep
	return out
}

// holding reports whether a notice waits on its window.
func (c *changeCoalescer) holding() bool { return len(c.order) > 0 }

// next is when the earliest held notice comes due; zero when none waits.
func (c *changeCoalescer) next() time.Time {
	var at time.Time
	for _, topic := range c.order {
		t := c.last[topic].Add(c.every)
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	return at
}

// mergeTailRows folds a later run's rows into what the stream holds unsent,
// each binding's rows in commit order, the bindings in index order.
func mergeTailRows(held, more []viewTailBindingBody) []viewTailBindingBody {
	if len(held) == 0 {
		return more
	}
	at := map[int]int{}
	for i, b := range held {
		at[b.Binding] = i
	}
	for _, b := range more {
		i, ok := at[b.Binding]
		if !ok {
			at[b.Binding] = len(held)
			held = append(held, b)
			continue
		}
		h := &held[i]
		h.Metric = append(h.Metric, b.Metric...)
		h.Property = append(h.Property, b.Property...)
		h.Events = append(h.Events, b.Events...)
		h.Logs = append(h.Logs, b.Logs...)
	}
	sort.Slice(held, func(i, j int) bool { return held[i].Binding < held[j].Binding })
	return held
}
