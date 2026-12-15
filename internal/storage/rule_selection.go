package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// readComponentBindings reads every event rule binding reaching a component
// (its own, its product's, its endpoints' transports'), in the write's
// transaction (#3252). A write that moves what reaches a component (its
// product, a binding) reads one before and one after, and rebind acts on the
// difference.
func readComponentBindings(ctx context.Context, tx pgx.Tx, componentID string) ([]bindingRow, error) {
	return readBindings(ctx, tx, componentID, "")
}

// readBindings is readComponentBindings narrowed to one rule when ruleID is
// set.
func readBindings(ctx context.Context, tx pgx.Tx, componentID, ruleID string) ([]bindingRow, error) {
	rule := ""
	args := []any{componentID}
	if ruleID != "" {
		rule = "$2::uuid"
		args = append(args, ruleID)
	}
	var raw []byte
	if err := tx.QueryRow(ctx, `select `+componentBindingsSQL("$1::uuid", rule), args...).Scan(&raw); err != nil {
		return nil, fmt.Errorf("storage: rule bindings of %s: %w", componentID, err)
	}
	return decodeBindings(raw)
}

// readBindingsOn is readComponentBindings as the component reads on product,
// the product it is leaving: a move's before picture.
func readBindingsOn(ctx context.Context, tx pgx.Tx, componentID, productID string) ([]bindingRow, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, `select `+componentBindingsOnSQL("$1::uuid", "$2::uuid", ""), componentID, productID).Scan(&raw); err != nil {
		return nil, fmt.Errorf("storage: rule bindings of %s on %s: %w", componentID, productID, err)
	}
	return decodeBindings(raw)
}

// lockProductRows takes the product rows in id order, each once, in mode
// (share or update): the row a product binding's write and a component's
// move serialize on, above the rule rows (newRuleEvaluator's lock order).
func lockProductRows(ctx context.Context, tx pgx.Tx, mode string, ids ...string) error {
	var keep []string
	for _, id := range ids {
		if id != "" {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `select 1 from product where id = any($1::uuid[]) order by id for `+mode, keep); err != nil {
		return fmt.Errorf("storage: lock products: %w", err)
	}
	return nil
}

// reselectCandidates reads the enabled event rules whose bindings reaching a
// component differ between before and after, FOR UPDATE in id order, as a
// rule write does (the lock order newRuleEvaluator documents). An ingest
// holds the rules it judges by FOR SHARE for its batch, so a share lock here
// would not wait for a batch that judged under the old bindings: its firing
// on a rule the component left would commit after the release saw nothing to
// end, and stay stranded. FOR UPDATE waits for that batch and then sees what
// it wrote; a batch starting after it waits in turn and reads the new
// bindings. A rule whose bindings did not move is never read or re-primed.
func reselectCandidates(ctx context.Context, tx pgx.Tx, before, after []bindingRow) ([]EventRule, error) {
	var ids []string
	for _, id := range boundRuleIDs(slices.Concat(before, after)) {
		if !sameBindings(before, after, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule
		where enabled and id = any($1::uuid[]) order by id for update`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: reselect event rules: %w", err)
	}
	defer rows.Close()
	var out []EventRule
	for rows.Next() {
		r, err := scanEventRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ruleReselect is a reselect's first phase: the bindings reaching one
// component either side of a write that moved them (its product changed),
// and the candidate rules, read and held FOR UPDATE.
type ruleReselect struct {
	before, after []bindingRow
	candidates    []EventRule
}

// lockReselect reads and locks the candidate rules of a component's move from
// one set of bindings to another (reselectCandidates). A move that leaves
// every rule's bindings as they were locks nothing and leaves nothing to
// apply.
//
// It runs in two phases a caller can split: lockReselect reads and locks the
// candidate rules, and applyReselect judges. A write that also marks calc
// rules (a product change does) marks between the two, keeping the lock
// order a sample write takes: the event rule rows, then the calc marks, then
// the series and health locks the judging takes (calc_eval.go).
func lockReselect(ctx context.Context, tx pgx.Tx, before, after []bindingRow) (ruleReselect, error) {
	rs := ruleReselect{before: before, after: after}
	var err error
	rs.candidates, err = reselectCandidates(ctx, tx, before, after)
	return rs, err
}

// lockMoveReselect is lockReselect for a component's move off priorProduct,
// in the move's transaction after the component row is written, its row and
// both products' rows already held (the caller took them before reading
// before). It locks the candidate rules, then reads both pictures again, so
// the rebind judges by the bindings as they stand once every rule it waited
// on is held: only a transport's binding can have moved while it waited, and
// a rule that came in that way is locked too.
func lockMoveReselect(ctx context.Context, tx pgx.Tx, componentID, priorProduct string, before []bindingRow) (ruleReselect, error) {
	after, err := readComponentBindings(ctx, tx, componentID)
	if err != nil {
		return ruleReselect{}, err
	}
	rs, err := lockReselect(ctx, tx, before, after)
	if err != nil || len(rs.candidates) == 0 {
		return rs, err
	}
	if rs.before, err = readBindingsOn(ctx, tx, componentID, priorProduct); err != nil {
		return rs, err
	}
	if rs.after, err = readComponentBindings(ctx, tx, componentID); err != nil {
		return rs, err
	}
	held := map[string]bool{}
	for _, r := range rs.candidates {
		held[r.ID] = true
	}
	more, err := reselectCandidates(ctx, tx, rs.before, rs.after)
	if err != nil {
		return rs, err
	}
	for _, r := range more {
		if !held[r.ID] {
			rs.candidates = append(rs.candidates, r)
		}
	}
	return rs, nil
}

// lockEndpointReselect is lockReselect for an endpoint just added to a
// component on transport, in the create's transaction after the endpoint row
// is written. An endpoint is named by its transport, one per component, so the
// bindings on that transport reach the component through it alone: the before
// picture is the after one without them. It locks the candidate rules, then
// reads the bindings again, as lockMoveReselect does, so the rebind evaluates by
// the bindings as they stand once every rule it waited on is held, and a rule
// a binding write brought in while it waited is locked too.
func lockEndpointReselect(ctx context.Context, tx pgx.Tx, componentID, transport string) (ruleReselect, error) {
	pictures := func() (before, after []bindingRow, err error) {
		if after, err = readComponentBindings(ctx, tx, componentID); err != nil {
			return nil, nil, err
		}
		before = slices.DeleteFunc(slices.Clone(after), func(b bindingRow) bool {
			return b.Level == bindTransport && b.Transport == transport
		})
		return before, after, nil
	}
	before, after, err := pictures()
	if err != nil {
		return ruleReselect{}, err
	}
	rs, err := lockReselect(ctx, tx, before, after)
	if err != nil || len(rs.candidates) == 0 {
		return rs, err
	}
	if rs.before, rs.after, err = pictures(); err != nil {
		return rs, err
	}
	held := map[string]bool{}
	for _, r := range rs.candidates {
		held[r.ID] = true
	}
	more, err := reselectCandidates(ctx, tx, rs.before, rs.after)
	if err != nil {
		return rs, err
	}
	for _, r := range more {
		if !held[r.ID] {
			rs.candidates = append(rs.candidates, r)
		}
	}
	return rs, nil
}

// applyReselect is a reselect's second phase on the component, at one now:
// each candidate rule is rebound from the bindings before to those after.
func (p *PG) applyReselect(ctx context.Context, tx pgx.Tx, actorID string, rs ruleReselect, componentID string) error {
	if len(rs.candidates) == 0 {
		return nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	o, err := newRuleMatcher(p, nil).ownerFacts(ctx, tx, componentID)
	if err != nil {
		return err
	}
	for _, r := range rs.candidates {
		if err := p.rebind(ctx, tx, actorID, r, o, rs.before, rs.after, now); err != nil {
			return err
		}
	}
	return nil
}

// rebind re-judges one rule on one component after a write moved the
// bindings reaching it from before to after (#2475, #3252), inside the
// write's transaction, the caller holding the rule's row FOR UPDATE. Each of
// the component's instances the rule has a series, a firing or a streak on is
// judged by the rule as each side's bindings make it (effectiveRule):
//
//   - one the rule now evaluates and did not before judges its newest
//     samples, as primeRule does for a rule, so a condition that already
//     holds on a transition-only input opens (after the sustain, through the
//     sweep) rather than waiting on a sample that will not come;
//   - one it no longer evaluates (unbound, or an override disabled it) ends
//     its firing there (with its clear event and the alarm it resolves) and
//     drops its streak, so a sustain under way never fires;
//   - one it evaluates either side under a materially different rule (an
//     override's criteria or sustain) starts its streak over and primes, as a
//     rule's own material edit does, its firing kept; a severity turned on or
//     off there opens or resolves its alarm (settleFiringSeverity);
//   - one it evaluates the same either side is left alone: no second firing,
//     no second fire event.
//
// actorID is the writer the ends' alarm audit rows name ("" the system).
// Nothing is published: the step's writes are the evaluator's own, so a lab
// run with no bus sees them.
func (p *PG) rebind(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, o *ruleOwner, before, after []bindingRow, now time.Time) error {
	series, err := p.newestSamplesOfComponent(ctx, tx, r.SampleLane, r.SampleKey, o.comp.ID)
	if err != nil {
		return err
	}
	samples := map[string][]seriesSample{}
	var instances []string
	for _, inst := range instanceSamples(series) {
		samples[inst[0].instance] = inst
		instances = append(instances, inst[0].instance)
	}
	firing := map[string]bool{}
	rows, err := tx.Query(ctx, `select instance, true from component_event_rule_firing where rule_id = $1::uuid and component_id = $2::uuid
		union all select instance, false from component_event_rule_state where rule_id = $1::uuid and component_id = $2::uuid`, r.ID, o.comp.ID)
	if err != nil {
		return fmt.Errorf("storage: rule %s held on %s: %w", r.Name, o.comp.Name, err)
	}
	for rows.Next() {
		var inst string
		var fired bool
		if err := rows.Scan(&inst, &fired); err != nil {
			rows.Close()
			return err
		}
		firing[inst] = firing[inst] || fired
		instances = append(instances, inst)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	slices.Sort(instances)
	for _, inst := range slices.Compact(instances) {
		was, wasOn := effectiveRule(r, levelsFor(before, r, inst))
		is, isOn := effectiveRule(r, levelsFor(after, r, inst))
		switch {
		case wasOn && !isOn:
			if err := p.releaseRuleInstance(ctx, tx, actorID, was, o.comp, inst); err != nil {
				return err
			}
		case !wasOn && isOn:
			if s, ok := samples[inst]; ok {
				if err := p.primeSeries(ctx, tx, is, o, s, now); err != nil {
					return err
				}
			}
		case wasOn && isOn:
			if materialRuleChange(was, is) {
				if err := dropRuleStreak(ctx, tx, is, o.comp.ID, inst); err != nil {
					return err
				}
				if s, ok := samples[inst]; ok {
					if err := p.primeSeries(ctx, tx, is, o, s, now); err != nil {
						return err
					}
				}
			}
			if firing[inst] {
				if err := p.settleFiringSeverity(ctx, tx, actorID, was, is, o, inst); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// releaseRuleInstance ends a rule's firing on one component and instance it
// no longer evaluates (with its clear event and the alarm it resolves) and
// drops its streak there, under the series lock.
func (p *PG) releaseRuleInstance(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, comp Component, instance string) error {
	if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(r.ID, comp.ID, instance)); err != nil {
		return err
	}
	if err := p.endFiring(ctx, tx, actorID, r, &comp, instance, transitionSample{}, clearCause{}); err != nil {
		return err
	}
	return dropRuleStreak(ctx, tx, r, comp.ID, instance)
}

// dropRuleStreak drops a rule's streak on one component and instance, under
// the series lock.
func dropRuleStreak(ctx context.Context, tx pgx.Tx, r EventRule, componentID, instance string) error {
	if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(r.ID, componentID, instance)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`,
		r.ID, componentID, instance); err != nil {
		return fmt.Errorf("storage: rule %s drop streak: %w", r.Name, err)
	}
	return nil
}
