package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A correlation rule's when (#4197, ADR-4197). It reads what the two components
// said of themselves when their events happened, so that is saved with the alarm
// as it opens (saveFacts) and never read again. Only the values a rule in force can
// read are saved: with no such rule, nothing here runs and no statement changes.

// correlationWhenBudget is how long one round may spend running whens. Past it
// none holds, so each alarm left stands alone and people are told.
const correlationWhenBudget = time.Second

// correlationForm is one form of one rule: the rule, and the version it is from.
type correlationForm struct {
	rule  string
	since int64
}

func formOf(r correlate.Rule) correlationForm { return correlationForm{r.ID, r.Since} }

// correlationWhens is the whens of a set of rules, and the values to save for them.
type correlationWhens struct {
	of map[correlationForm]*rules.CorrelationWhen // nil for one that does not compile
	// saves is the values to save of an alarm's component, by the value the alarm's
	// rule reads: those the alarm may be asked about at either end of a rule. A key
	// with none is in it when a rule reads the component's type or product alone.
	saves map[string][]rules.CorrelationRead
}

// any reports whether a rule has a when, so that the statements read for them.
func (w *correlationWhens) any() bool { return w != nil && (len(w.of) > 0 || len(w.saves) > 0) }

// savedKeys is the keys whose alarms have values saved as they open.
func (w *correlationWhens) savedKeys() []string {
	if w == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(w.saves))
}

// withRelatedSaves adds the values the whens of the related_to rules read of an
// alarm, so that they are saved as it opens, like any other. Those rules are not
// the chooser's: nothing else of them is kept here.
func withRelatedSaves(ctx context.Context, q querier, w *correlationWhens) (*correlationWhens, error) {
	rows, err := q.Query(ctx, `select events, related_events, "when" from correlation_rule where enabled and type = 'related_to' and "when" <> ''`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the related_to rules with a when: %w", err)
	}
	type saving struct {
		event   []CorrelationEvent
		related []CorrelationRelated
		text    string
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (saving, error) {
		var r saving
		err := row.Scan(&r.event, &r.related, &r.text)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read the related_to rules with a when: %w", err)
	}
	for _, r := range all {
		compiled, err := compiledWhen(ctx, q, r.text)
		if err != nil {
			continue // the matching pass says which rule it is
		}
		for _, read := range compiled.Reads() {
			var keys []string
			if read.Side == rules.SideRelatedEvent {
				for _, x := range r.related {
					keys = append(keys, x.SampleKey)
				}
			} else {
				for _, e := range r.event {
					keys = append(keys, e.SampleKey)
				}
			}
			read.Side = ""
			for _, key := range keys {
				if key == "" {
					continue
				}
				if w == nil {
					w = &correlationWhens{}
				}
				if w.saves == nil {
					w.saves = map[string][]rules.CorrelationRead{}
				}
				if !slices.Contains(w.saves[key], read) {
					w.saves[key] = append(w.saves[key], read)
				}
			}
		}
	}
	return w, nil
}

// newCorrelationWhens compiles the whens in texts, those of the forms of rs. One
// that no longer compiles, since a value it names was removed, never holds.
func newCorrelationWhens(ctx context.Context, q querier, rs []correlate.Rule, texts map[correlationForm]string) (*correlationWhens, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	catalog, err := catalogEnvSpec(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	out := &correlationWhens{of: map[correlationForm]*rules.CorrelationWhen{}, saves: map[string][]rules.CorrelationRead{}}
	for _, r := range rs {
		text, has := texts[formOf(r)]
		// Once a form: its pairs all ask the one expression.
		if _, done := out.of[formOf(r)]; !has || done {
			continue
		}
		w, err := rules.CompileCorrelation(rules.CorrelationEnvSpec{Property: catalog.Property, Metric: catalog.Metric}, text)
		if err != nil {
			slog.Warn("a correlation rule's when does not compile, so the rule links nothing", "facility", "rules", "rule", r.Name, "error", err.Error())
			w = nil
		}
		out.of[formOf(r)] = w
	}
	for key, at := range asked(rs) {
		for _, side := range []struct {
			name  string
			forms []correlationForm
		}{{rules.SideEvent, at.event}, {rules.SideRelatedEvent, at.related}} {
			for _, f := range side.forms {
				w := out.of[f]
				if w == nil || !w.ReadsFacts() {
					continue
				}
				if _, had := out.saves[key]; !had {
					out.saves[key] = nil
				}
				for _, r := range w.Reads() {
					if r.Side != side.name {
						continue
					}
					r.Side = ""
					if !slices.Contains(out.saves[key], r) {
						out.saves[key] = append(out.saves[key], r)
					}
				}
			}
		}
	}
	return out, nil
}

// askedAt is the rules an alarm of one key may be asked by, at either end.
type askedAt struct{ event, related []correlationForm }

// asked is, for each value the rules name, the rules whose when may be asked of an
// alarm that reads it: as the event, every rule on the way up from it, and as the
// related event, every rule on a way that ends at it.
func asked(rs []correlate.Rule) map[string]*askedAt {
	out := map[string]*askedAt{}
	at := func(key string) *askedAt {
		if out[key] == nil {
			out[key] = &askedAt{}
		}
		return out[key]
	}
	add := func(to *[]correlationForm, f correlationForm) {
		if !slices.Contains(*to, f) {
			*to = append(*to, f)
		}
	}
	// up is the keys one step up from each key, and above the keys a way up from
	// key passes, itself among them.
	up, stepped := map[string][]string{}, map[[2]string]bool{}
	for _, r := range rs {
		if step := [2]string{r.Event, r.Related}; !r.Downstream && !stepped[step] {
			stepped[step] = true
			up[r.Event] = append(up[r.Event], r.Related)
		}
	}
	above := func(key string) []string {
		keys, seen := []string{key}, map[string]bool{key: true}
		for i := 0; i < len(keys); i++ {
			for _, next := range up[keys[i]] {
				if !seen[next] {
					seen[next] = true
					keys = append(keys, next)
				}
			}
		}
		return keys
	}
	// passing is, for each key, the events whose way up passes it. Each event is
	// walked once, however many pairs name it.
	passing, walked := map[string][]string{}, map[string]bool{}
	for _, x := range rs {
		if walked[x.Event] {
			continue
		}
		walked[x.Event] = true
		for _, key := range above(x.Event) {
			passing[key] = append(passing[key], x.Event)
		}
	}
	type valueOfForm struct {
		form correlationForm
		key  string
	}
	climbed, reached := map[valueOfForm]bool{}, map[valueOfForm]bool{}
	for _, r := range rs {
		if r.Downstream {
			add(&at(r.Event).event, formOf(r))
			add(&at(r.Related).related, formOf(r))
			continue
		}
		// A rule's pairs share their values, so each is walked once a form.
		if up := (valueOfForm{formOf(r), r.Related}); !climbed[up] {
			climbed[up] = true
			for _, key := range above(r.Related) {
				add(&at(key).related, up.form)
			}
		}
		if under := (valueOfForm{formOf(r), r.Event}); !reached[under] {
			reached[under] = true
			for _, event := range passing[r.Event] {
				add(&at(event).event, under.form)
			}
		}
	}
	return out
}

// whenRun runs the whens of one round, within its budget.
type whenRun struct {
	left time.Duration
	// unsaved is the alarms whose rules could not be asked, by rule: a value the
	// when reads was not saved when the event happened.
	unsaved map[string]map[string]bool
	failed  map[string]error // the first failure of each rule that is its own, by name
	lists   *listWorld       // what the whens that read a list are answered from (#4578)
	// unread says the lists are not read, and stand empty: an alarm is opening.
	unread bool
	// answered is what a when that reads lists alone said of them: one cause's
	// lists are asked about by every alarm under it, and walking them for each
	// grows with the square of the outage.
	answered map[aroundAsked]bool
	unasked  map[string]bool // the alarms a when could not be checked for
}

type aroundAsked struct {
	when   *rules.CorrelationWhen
	around [2]*rules.CorrelationAround
}

func (run *whenRun) isUnasked(alarmID string) bool { return run.unasked[alarmID] }

func newWhenRun() *whenRun {
	return &whenRun{left: correlationWhenBudget, unsaved: map[string]map[string]bool{}, failed: map[string]error{}}
}

// noLists is a side's lists where they are not read.
var noLists = &rules.CorrelationAround{}

// fitsUnread reports whether w holds with the lists it reads unread, as an alarm
// opens, and reads nothing else: no value, type or relationship.
func fitsUnread(w *rules.CorrelationWhen) bool {
	if w == nil || !w.ReadsAroundAlone() {
		return false
	}
	var p rules.CorrelationPair
	// The sides in the order bind lists them: the event's, then the related event's.
	event, related := w.AroundRead()
	if event {
		p.Around[0] = noLists
	}
	if related {
		p.Around[1] = noLists
	}
	holds, err := w.Holds(p)
	return err == nil && holds
}

var errWhensTookTooLong = errors.New("the rules' whens took too long together")

// bind gives r its when, to be asked in this run.
func (run *whenRun) bind(r *correlate.Rule, w *rules.CorrelationWhen) {
	name, id, downstream, shipped := r.Name, r.ID, r.Downstream, r.Shipped
	if w != nil {
		r.Checks = w.Checks()
	}
	r.When = func(event, related correlate.Alarm, e correlate.Edge) bool {
		if w == nil {
			return false
		}
		mark := func() {
			if run.unasked == nil {
				run.unasked = map[string]bool{}
			}
			run.unasked[event.ID] = true
		}
		p := rules.CorrelationPair{Protocol: e.Protocol, EventPort: e.DependentPort, RelatedPort: e.Port}
		if downstream {
			p.EventPort, p.RelatedPort = e.Port, e.DependentPort
		}
		at, from := e.Dependent, e.Upstream
		if downstream {
			at, from = e.Upstream, e.Dependent
		}
		// A person's rule may claim on what is not there (none, !any, a count of
		// nothing), and an unread list is not that: it waits for the sweep. The
		// shipped whens are written to claim nothing from an empty list.
		if run.unread && !shipped && w.ReadsAround() {
			return false
		}
		// Only the sides the when reads are listed: the rest would be built for
		// nothing, once for every alarm.
		readsEvent, readsRelated := w.AroundRead()
		for i, side := range [2]struct {
			reads bool
			at    string
		}{{readsEvent, at}, {readsRelated, from}} {
			switch {
			case !side.reads:
			case run.unread:
				p.Around[i] = noLists
			default:
				p.Around[i] = run.lists.of(w, i, side.at, related.Since)
			}
		}
		asked, once := aroundAsked{w, p.Around}, w.ReadsAroundAlone()
		if holds, ok := run.answered[asked]; once && ok {
			return holds
		}
		if run.left <= 0 {
			run.warn(name, errWhensTookTooLong)
			mark()
			return false
		}
		p.Event, _ = event.Facts.(*rules.CorrelationFacts)
		p.Related, _ = related.Facts.(*rules.CorrelationFacts)
		began := time.Now()
		holds, err := w.Holds(p)
		run.left -= time.Since(began)
		switch {
		case errors.Is(err, rules.ErrValueNotSaved):
			if run.unsaved[id] == nil {
				run.unsaved[id] = map[string]bool{}
			}
			run.unsaved[id][event.ID] = true
			mark()
		case err != nil && !errors.Is(err, rules.ErrValueNotReported) && !errors.Is(err, rules.ErrValueSeveral):
			run.warn(name, err)
			mark()
		}
		if once && err == nil {
			if run.answered == nil {
				run.answered = map[aroundAsked]bool{}
			}
			run.answered[asked] = holds
		}
		return holds && err == nil
	}
}

// warn says of a rule, once a round, that it could not be asked.
func (run *whenRun) warn(name string, err error) {
	if run.failed[name] == nil {
		run.failed[name] = err
		slog.Warn("a correlation rule's when could not be run, so the rule linked nothing where it failed", "facility", "rules", "rule", name, "error", err.Error())
	}
}

// parseFacts reads what was saved of an alarm's component.
func parseFacts(text string) (*rules.CorrelationFacts, error) {
	return rules.ParseCorrelationFacts(text)
}

// saveFacts saves, on the alarms a round raised, what their components say of
// themselves now, as far as the rules in force may ask, and gives it to the round.
// An alarm for an event that happened earlier gets none: the values are those of
// now. It runs in a savepoint: when it fails nothing is saved, so no rule that
// reads a value fits and the alarm stands alone.
func (p *PG) saveFacts(ctx context.Context, tx pgx.Tx, set *ruleSet, round *correlate.Round) error {
	if !set.whens.any() {
		return nil
	}
	raised := map[string]bool{}
	for _, id := range round.Raised {
		raised[id] = true
	}
	var at []int
	var components, props, metrics []string
	for i, a := range round.Alarms {
		reads, asked := set.whens.saves[a.Key]
		if !asked || !raised[a.ID] {
			continue
		}
		at = append(at, i)
		components = append(components, a.Component)
		for _, r := range reads {
			list := &props
			if r.Metric {
				list = &metrics
			}
			if !slices.Contains(*list, r.Key) {
				*list = append(*list, r.Key)
			}
		}
	}
	if len(at) == 0 {
		return nil
	}
	facts := map[string]*rules.CorrelationFacts{}
	err := p.inCorrelationSavepoint(ctx, tx, correlationWait, func() error {
		// The evaluator's own notes of what it read are not this read's to add to.
		quiet := context.WithValue(context.WithValue(ctx, streakWritesKey{}, (*streakWrites)(nil)), managerSinkKey{}, (*managerSink)(nil))
		components := distinctIDs(components)
		values, err := p.memberValuesOf(quiet, tx, components, nil, props, metrics)
		if err != nil {
			return err
		}
		kinds, err := componentKinds(ctx, tx, components)
		if err != nil {
			return err
		}
		ids, texts := make([]string, len(at)), make([]string, len(at))
		for n, i := range at {
			a := round.Alarms[i]
			f := kinds[a.Component]
			for _, r := range set.whens.saves[a.Key] {
				f.Save(r, values[a.Component][r.Key])
			}
			text, err := json.Marshal(f)
			if err != nil {
				return err
			}
			ids[n], texts[n] = a.ID, string(text)
			facts[a.ID] = &f
		}
		wrote, err := collectStrings(ctx, tx, `update alarm a set correlation_facts = t.facts::jsonb from unnest($1::uuid[], $2::text[]) as t(id, facts)
			where a.id = t.id and a.event_at is null returning a.id::text`, ids, texts)
		if err != nil {
			return err
		}
		for id := range facts {
			if !slices.Contains(wrote, id) {
				delete(facts, id)
			}
		}
		return nil
	})
	if errors.Is(err, errNotCorrelated) {
		slog.Warn("what the components said when their alarms opened could not be saved, so no rule that reads it groups them", "facility", "rules", "alarms", len(at), "error", err.Error())
		for _, i := range at {
			round.Alarms[i].Facts = (*rules.CorrelationFacts)(nil)
		}
		return nil
	}
	if err != nil {
		return err
	}
	for _, i := range at {
		if f := facts[round.Alarms[i].ID]; f != nil {
			round.Alarms[i].Facts = f
		}
	}
	return nil
}

// componentKinds is each component's type and product by name, as facts with no
// value saved yet.
func componentKinds(ctx context.Context, q querier, components []string) (map[string]rules.CorrelationFacts, error) {
	rows, err := q.Query(ctx, `select c.id::text, coalesce(t.name, ''), coalesce(p.name, '') from component c
		left join product p on p.id = c.product_id left join component_type t on t.id = p.component_type_id where c.id = any($1::uuid[])`, components)
	if err != nil {
		return nil, fmt.Errorf("storage: read the components' products: %w", err)
	}
	out := map[string]rules.CorrelationFacts{}
	var id string
	var f rules.CorrelationFacts
	if _, err := pgx.ForEachRow(rows, []any{&id, &f.Type, &f.Product}, func() error { out[id] = f; return nil }); err != nil {
		return nil, fmt.Errorf("storage: read the components' products: %w", err)
	}
	return out, nil
}

// factsSQL is the saved facts of the alarm a, as text. An alarm with none opened
// before a rule read any, or is about an earlier event: its component's type and
// product are as they are now, and it has no values.
const factsSQL = `coalesce(a.correlation_facts::text, (select json_build_object('type', t.name, 'product', p.name)::text
		from component c left join product p on p.id = c.product_id left join component_type t on t.id = p.component_type_id where c.id = a.component_id), '')`

// severalValues says whether a component that reports key reports more than one
// value of it, and names some of the parts they come from: a port's own fact, or
// a key that some component or driver reports by several parts and none reports as
// one value. A key reported both ways is let through: a battery is one value on a
// camera and two on a receiver with two packs, and on that one the rule does not
// fit (rules.ErrValueSeveral). It names only parts a driver declares, never one it
// found on a component, and without fleet, for a reader who may not open every
// component, it does not look at what components report at all.
func severalValues(ctx context.Context, q querier, key string, fleet bool) (string, bool, error) {
	var parts []string
	var table, one bool
	if err := q.QueryRow(ctx, `
		with s as (
			select o.owner_id, o.instance from property_observed o join property_type_in_effect() t on t.id = o.property_type_id
				where $2 and t.name = $1 and o.component_id is not null
			union
			select m.owner_id, m.instance from metric_series m join metric_type_in_effect() t on t.id = m.metric_type_id
				where $2 and t.name = $1 and m.owner_kind = 'component'
		), named as (
			select d.id, e.n from driver d, lateral (
				select distinct substr(x #>> '{}', length($1) + 2, length(x #>> '{}') - length($1) - 2) as n
				from (select jsonb_path_query(d.spec, '$.polls[*].emits[*].name') as x union select jsonb_path_query(d.spec, '$.listeners[*].emits[*].name')) l
				where starts_with(x #>> '{}', $1 || '[')) e
		), many as (
			select n from named where id in (select id from named group by id having count(*) > 1)
		)
		select coalesce((select array_agg(n) from (select distinct n from many order by n limit 3) m), '{}'),
			exists (select 1 from s group by owner_id having count(*) > 1 and not bool_or(instance = ''))
				or exists (select 1 from driver d where jsonb_path_exists(d.spec, '$.polls[*] ? ((`+pollReadsTable+`) || (`+pollReadsIdentifiedTable+`)).emits[*] ? (@.name == $k)', k.v)),
			exists (select 1 from s group by owner_id having count(*) = 1 or bool_or(instance = ''))
				or exists (select 1 from driver d where jsonb_path_exists(d.spec, '$.polls[*] ? (!((`+pollReadsTable+`) || (`+pollReadsIdentifiedTable+`))).emits[*] ? (@.name == $k)', k.v)
					or jsonb_path_exists(d.spec, '$.listeners[*].emits[*] ? (@.name == $k)', k.v))
		from (select jsonb_build_object('k', $1::text) as v) k`, key, fleet).Scan(&parts, &table, &one); err != nil {
		return "", false, fmt.Errorf("storage: read the parts that report %q: %w", key, err)
	}
	if len(parts) == 0 {
		parts = []string{"1"}
	} else {
		table = true
	}
	return strings.Join(parts, ", "), slices.Contains(portFactKeys(), key) || table && !one, nil
}

// savedCorrelationSpec is what a when is checked against as it is saved. failed holds
// what went wrong with the database while it was asked.
func savedCorrelationSpec(ctx context.Context, q querier, catalog rules.StandardEnvSpec, fleet bool) (spec rules.CorrelationEnvSpec, failed *error) {
	failed = new(error)
	return rules.CorrelationEnvSpec{Property: catalog.Property, Metric: catalog.Metric, Several: func(key string) (string, bool) {
		parts, several, err := severalValues(ctx, q, key, fleet)
		*failed = errors.Join(*failed, err)
		return parts, several
	}}, failed
}

// CorrelationWhenCheck is what checking a when found: the environment it was checked
// in, and why it does not compile (Refused) or what is worth saying of one that does.
type CorrelationWhenCheck struct {
	Env         expression.Env
	Diagnostics []expression.Diagnostic
	Refused     error
}

// CheckCorrelationWhen checks a when as saving a rule does, and saves nothing. It asks
// the catalog and the drivers which values come in several parts, and with fleet, for a
// caller who may read every component, what the components report too (severalValues).
func (p *PG) CheckCorrelationWhen(ctx context.Context, when string, fleet bool) (*CorrelationWhenCheck, error) {
	catalog, err := catalogEnvSpec(ctx, p.pool, nil)
	if err != nil {
		return nil, err
	}
	spec, failed := savedCorrelationSpec(ctx, p.pool, catalog, fleet)
	var out CorrelationWhenCheck
	out.Env, out.Diagnostics, out.Refused = rules.CheckCorrelation(spec, when)
	if *failed != nil {
		return nil, *failed
	}
	return &out, nil
}

// checkCorrelationWhen compiles a when as it is written, and refuses one that
// could not mean one thing. fleet is as severalValues has it.
func checkCorrelationWhen(ctx context.Context, q querier, when string, fleet bool) error {
	if strings.TrimSpace(when) == "" {
		return nil
	}
	catalog, err := catalogEnvSpec(ctx, q, nil)
	if err != nil {
		return err
	}
	spec, failed := savedCorrelationSpec(ctx, q, catalog, fleet)
	_, err = rules.CompileCorrelation(spec, when)
	if *failed != nil {
		return *failed
	}
	if err != nil {
		return fmt.Errorf("%w: when: %w", ErrCorrelationRuleInvalid, err)
	}
	return nil
}
