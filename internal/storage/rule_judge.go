package storage

import (
	"errors"
	"log/slog"
	"slices"
	"sync"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// ruleJudges holds each rule's compiled criteria per (rule, version, data
// type, override source) (#957, #3252), so every path that decides a sample
// (the ingest, the prime, the sweep, the reconcile scan and its settle)
// evaluates a program compiled once per rule version, never per sample or per
// batch. A rule write bumps the version and a binding write its updated_at,
// so an edit is a new key and needs no invalidation; the data type is in the
// key because it types the value the program reads. Bounded:
// past ruleJudgeCap entries the map starts over (keys are content-addressed,
// a recompile is cheap). The zero value is ready; safe for concurrent use.
type ruleJudges struct {
	mu     sync.Mutex
	judges map[ruleJudgeKey]compiled
	logged map[ruleJudgeKey]bool
}

// compiled is one rule version's compile: its judge, or the error that
// stopped it. A failure is held like a success, so a rule whose criteria
// cannot compile (a data type changed under them, a row the backfill left
// in short form) costs one compile per version, not one per sample.
type compiled struct {
	judge *rules.Judge
	err   error
}

type ruleJudgeKey struct {
	id       string
	version  int
	dataType string
	// from is the binding versions an override's criteria came from
	// (EventRule.criteriaFrom), "" for the rule's own: an override compiles
	// once per binding version, and an edit to it is a new key (#3252).
	from string
	// upstream is the keys the criteria read through relationships and their
	// types (#3634), "" for the rules that read none.
	upstream string
}

const ruleJudgeCap = 4096

func judgeKey(r EventRule) ruleJudgeKey {
	return ruleJudgeKey{r.ID, r.Version, r.dataType, r.criteriaFrom, r.upstream.print()}
}

// judge is the rule's compiled criteria, compiled on its version's first
// use; a compile error is cached and returned the same way.
func (j *ruleJudges) judge(r EventRule) (*rules.Judge, error) {
	k := judgeKey(r)
	j.mu.Lock()
	if c, ok := j.judges[k]; ok {
		j.mu.Unlock()
		return c.judge, c.err
	}
	j.mu.Unlock()
	jj, err := rules.CompileReading(r.SampleLane, r.dataType, r.FireCriteria, r.ClearCriteria, r.upstream.types())
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.judges == nil || len(j.judges) >= ruleJudgeCap {
		j.judges = map[ruleJudgeKey]compiled{}
	}
	if have, ok := j.judges[k]; ok {
		return have.judge, have.err
	}
	j.judges[k] = compiled{judge: jj, err: err}
	return jj, err
}

// withCriteriaNotes sets r's CriteriaError, CriteriaWarnings and Variables
// from the same cached compile the evaluator judges with: why its stored
// criteria do not compile, or the warnings they compile with and the
// variables they read.
func (p *PG) withCriteriaNotes(r *EventRule) {
	j, err := p.judges.judge(*r)
	r.CriteriaError, r.CriteriaWarnings, r.Variables = nil, nil, nil
	if err != nil {
		r.CriteriaError = criteriaFault(err)
		return
	}
	r.Variables = j.Variables()
	for _, w := range j.Warnings() {
		r.CriteriaWarnings = append(r.CriteriaWarnings, CriteriaFault{Field: w.Field, Line: w.Line, Column: w.Column, Message: w.Message, Code: w.Code})
	}
}

// criteriaFault is a criteria compile error as a reader sees it.
func criteriaFault(err error) *CriteriaFault {
	f := &CriteriaFault{Message: err.Error()}
	var ce *rules.CriteriaError
	if errors.As(err, &ce) {
		f.Field, f.Message = ce.Field, ce.Err.Error()
	}
	var ee *expression.Error
	if errors.As(err, &ee) {
		f.Line, f.Column, f.Message, f.Code = ee.Line, ee.Column, ee.Message, ee.Code
	}
	return f
}

// firstFault reports whether this is the first fault logged for the rule's
// version in this process, so a rule that cannot judge its samples (a run
// over its budget, a value its lane cannot read, criteria that do not
// compile) logs once per rule version per process, not once per sample.
func (j *ruleJudges) firstFault(r EventRule) bool {
	k := judgeKey(r)
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.logged == nil || len(j.logged) >= ruleJudgeCap {
		j.logged = map[ruleJudgeKey]bool{}
	}
	if j.logged[k] {
		return false
	}
	j.logged[k] = true
	return true
}

// decide is what one sample means for a rule on its owner, by the rule's
// compiled criteria: the sample of one instance, from the observer source
// names (ADR-2877). An error (the rule cannot judge the sample) is logged
// once per rule version and decides Hold, which breaks any streak the
// series held; the sample itself always lands. h is the series' window and
// age (ruleHistory), empty for a rule that reads neither.
func (p *PG) decide(r EventRule, o *ruleOwner, instance, source string, value any, h ruleHistory) (rules.Action, bool) {
	s := rules.Sample{Value: value, Key: r.SampleKey, Instance: instance, Source: source,
		Component: rules.Component{Name: o.comp.Name, Type: o.typeName, RelationshipInstances: h.instances}, Window: h.window, Age: h.age,
		Variables: h.vars, Upstream: h.upstream}
	action, err := p.decideSample(r, s)
	if errors.Is(err, rules.ErrNoUpstreamValue) {
		// The rule waits for the upstream's first value: no fault to log.
		return rules.Hold, false
	}
	if err != nil {
		if p.judges.firstFault(r) {
			slog.Warn("event rule cannot evaluate a sample; it holds (logged once per rule version per process)", "facility", "rules",
				"rule", r.Name, "version", r.Version, "component", o.comp.Name, "key", r.SampleKey, "error", err.Error())
		}
		return rules.Hold, false
	}
	return action, true
}

// observerValue is one observer's newest sample of an instance: who
// observed it (its source) and its value.
type observerValue struct {
	source string
	value  any
	// observedBy is the observing component that reported the value (its id),
	// "" for a value the owner reported itself (#3633).
	observedBy string
}

// decideObservers judges each observer's newest sample of one instance and
// reduces them the worst-case way (ADR-2877 point 6, as reconciliation's is
// reduces): Fire when any observer's sample fires, else Hold when any holds
// (a value between its fire and clear criteria), else Clear. So one
// observer's healthy reading never clears what another reports, and the
// instance clears once every observer does. decided is false when no
// sample could be judged; value is the sample that decided the action.
// holders are the observing components whose own sample fires the rule,
// sorted and with no repeat (#3633): the services that say so. A value the
// owner reported itself names none.
func (p *PG) decideObservers(r EventRule, o *ruleOwner, instance string, obs []observerValue, h ruleHistory) (action rules.Action, decided bool, value any, holders []string) {
	action = rules.Hold
	rank := -1
	for _, ov := range obs {
		a, ok := p.decide(r, o, instance, ov.source, ov.value, h)
		if !ok {
			continue
		}
		decided = true
		if a == rules.Fire {
			holders = addObserver(holders, ov.observedBy)
		}
		if n := actionRank(a); n > rank {
			rank, action, value = n, a, ov.value
		}
	}
	return action, decided, value, holders
}

// addObserver is a sorted set of observer ids with id in it, once; the set
// given is not changed. An empty id (an owner's own value) adds nothing.
func addObserver(set []string, id string) []string {
	i, found := slices.BinarySearch(set, id)
	if found || id == "" {
		return set
	}
	return slices.Insert(slices.Clone(set), i, id)
}

// dropObserver is a sorted set of observer ids without id; the set given is
// not changed.
func dropObserver(set []string, id string) []string {
	i, found := slices.BinarySearch(set, id)
	if !found {
		return set
	}
	return slices.Delete(slices.Clone(set), i, i+1)
}

// actionRank orders decisions worst first for decideObservers: a fire over
// a hold over a clear.
func actionRank(a rules.Action) int {
	switch a {
	case rules.Fire:
		return 2
	case rules.Hold:
		return 1
	}
	return 0
}

func (p *PG) decideSample(r EventRule, s rules.Sample) (rules.Action, error) {
	j, err := p.judges.judge(r)
	if err != nil {
		return rules.Hold, err
	}
	return j.Decide(s)
}
