package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A system event rule's live state and its rename (#3333), as every other
// rule kind has them: what it holds now, on the systems a caller may read,
// and a move of its name that leaves everything holding its uuid in place.

// SystemRuleMember is one read slot of a fill a system event rule holds: the
// slot, and its member by uuid and name, the member left out when the
// caller's component read does not admit it.
type SystemRuleMember struct {
	Slot          string
	ComponentID   string
	ComponentName string
}

// SystemRuleFiring is one fill a system event rule is firing on: the system,
// the fill's members, since it fired there.
type SystemRuleFiring struct {
	SystemID, SystemName string
	Members              []SystemRuleMember
	MembersHidden        int
	Since                time.Time
}

// SystemRuleOpenAlarm is an alarm a system event rule raised that is still
// open.
type SystemRuleOpenAlarm struct {
	AlarmID              string
	SystemID, SystemName string
	Members              []SystemRuleMember
	MembersHidden        int
	Severity             string
	RaisedAt             time.Time
}

// SystemRuleStreak is a fill's streak waiting out a sustain.
type SystemRuleStreak struct {
	SystemID, SystemName string
	Members              []SystemRuleMember
	MembersHidden        int
	Pending              string // fire, clear
	Since                time.Time
}

// SystemEventRuleLive is a system event rule's live state.
type SystemEventRuleLive struct {
	Firings []SystemRuleFiring
	Open    []SystemRuleOpenAlarm
	Pending []SystemRuleStreak
	// CriteriaError is why the rule's criteria no longer compile; nil when
	// they do.
	CriteriaError *CriteriaFault
}

// SystemEventRuleState reads a rule's live state by ref: its firings, its
// open alarms and its streaks waiting out a sustain, each on a system the
// visible system read admits, a fill's members named only within compRead.
func (p *PG) SystemEventRuleState(ctx context.Context, ref string, visible, compRead scope.Set) (*SystemEventRuleLive, error) {
	r, err := getSystemEventRule(ctx, p.pool, ref, false)
	if err != nil {
		return nil, err
	}
	out := &SystemEventRuleLive{Firings: []SystemRuleFiring{}, Open: []SystemRuleOpenAlarm{}, Pending: []SystemRuleStreak{}, CriteriaError: r.CriteriaError}
	f := newReadFilter(systemTable, visible, 2)
	args := append([]any{r.ID}, f.Args...)
	members := newMemberNamer(compRead)
	read := func(sql, what string, each func(row pgx.Row) error) error {
		rows, err := p.pool.Query(ctx, f.With+sql, args...)
		if err != nil {
			return fmt.Errorf("storage: system event rule %s %s: %w", r.Name, what, err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := each(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := read(`select x.system_id::text, s.name, x.identity, x.since from system_event_rule_firing x join system s on s.id = x.system_id
		where x.rule_id = $1::uuid and `+f.Pred("x.system_id")+` order by x.since, s.name, x.identity`, "firings", func(row pgx.Row) error {
		var k SystemRuleFiring
		var identity string
		if err := row.Scan(&k.SystemID, &k.SystemName, &identity, &k.Since); err != nil {
			return err
		}
		k.Members, k.MembersHidden = members.add(identity)
		out.Firings = append(out.Firings, k)
		return nil
	}); err != nil {
		return nil, err
	}
	prefix := systemRuleDedupPrefix(r.ID)
	if err := read(`select a.id::text, a.system_id::text, s.name, a.dedup_key, a.severity, a.raised_at from alarm a join system s on s.id = a.system_id
		where a.system_event_rule_id = $1::uuid and a.cleared_at is null and `+f.Pred("a.system_id")+` order by a.raised_at, a.id`, "open alarms", func(row pgx.Row) error {
		var o SystemRuleOpenAlarm
		var dedup string
		if err := row.Scan(&o.AlarmID, &o.SystemID, &o.SystemName, &dedup, &o.Severity, &o.RaisedAt); err != nil {
			return err
		}
		o.Members, o.MembersHidden = members.add(strings.TrimPrefix(dedup, prefix))
		out.Open = append(out.Open, o)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read(`select x.system_id::text, s.name, x.identity, x.pending, x.since from system_event_rule_state x join system s on s.id = x.system_id
		where x.rule_id = $1::uuid and `+f.Pred("x.system_id")+` order by x.since, s.name, x.identity`, "streaks", func(row pgx.Row) error {
		var k SystemRuleStreak
		var identity string
		if err := row.Scan(&k.SystemID, &k.SystemName, &identity, &k.Pending, &k.Since); err != nil {
			return err
		}
		k.Members, k.MembersHidden = members.add(identity)
		out.Pending = append(out.Pending, k)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := members.name(ctx, p.pool); err != nil {
		return nil, err
	}
	for i := range out.Firings {
		out.Firings[i].Members, out.Firings[i].MembersHidden = members.named(out.Firings[i].Members)
	}
	for i := range out.Open {
		out.Open[i].Members, out.Open[i].MembersHidden = members.named(out.Open[i].Members)
	}
	for i := range out.Pending {
		out.Pending[i].Members, out.Pending[i].MembersHidden = members.named(out.Pending[i].Members)
	}
	return out, nil
}

// memberNamer gathers the members a state's fills name, then names those the
// component read admits in one read and leaves the rest out, counted.
type memberNamer struct {
	read  scope.Set
	ids   []string
	names map[string]string
}

func newMemberNamer(read scope.Set) *memberNamer { return &memberNamer{read: read} }

// add reads a fill's identity (slot=member,...) into its members, by uuid.
func (m *memberNamer) add(identity string) ([]SystemRuleMember, int) {
	out := []SystemRuleMember{}
	for _, s := range identitySlots(identity) {
		out = append(out, SystemRuleMember{Slot: s.Slot, ComponentID: s.ComponentID})
		m.ids = append(m.ids, s.ComponentID)
	}
	return out, 0
}

func (m *memberNamer) name(ctx context.Context, q querier) error {
	m.names = map[string]string{}
	if len(m.ids) == 0 {
		return nil
	}
	f := newReadFilter(componentTable, m.read, 2)
	rows, err := q.Query(ctx, f.With+`select id::text, name from component where id::text = any($1::text[]) and `+f.Pred("id"),
		append([]any{m.ids}, f.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: name a rule's members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, n string
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		m.names[id] = n
	}
	return rows.Err()
}

// named keeps the members the component read admits, by name, and counts the
// rest; a slot whose member is hidden is still listed, without the member.
func (m *memberNamer) named(ms []SystemRuleMember) ([]SystemRuleMember, int) {
	hidden := 0
	for i := range ms {
		if n, ok := m.names[ms[i].ComponentID]; ok {
			ms[i].ComponentName = n
			continue
		}
		ms[i].ComponentID = ""
		hidden++
	}
	return ms, hidden
}

// RenameSystemEventRule moves an operator rule's name, the address an
// operator types, as every rule kind's rename does: nothing that refers to
// the rule moves, since its bindings, firings, streaks and alarms hold its
// uuid, and it is no edit of what the rule evaluates, so its version does not
// change. Another rule's explains, which names the rules it explains by name,
// follows the new name. An official rule keeps its name
// (ErrSystemEventRuleOfficial), a taken name is ErrSystemEventRuleExists, an
// illegal one ErrSystemEventRuleInvalid. It needs an all-scope grant. Audited.
func (p *PG) RenameSystemEventRule(ctx context.Context, actorID, ref, newName string, action scope.Set) (*SystemEventRule, error) {
	if !action.All {
		return nil, ErrSystemEventRuleForbidden
	}
	if err := ValidateName("system_event_rule", newName); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSystemEventRuleInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The rules whose explains it rewrites are taken first, FOR NO KEY
	// UPDATE, then the rule: an edit of one of them takes its own row, then
	// FOR KEY SHARE the rules it explains, so the rename taking this rule's
	// row before theirs would close a cycle with it.
	if _, err := tx.Exec(ctx, `select 1 from system_event_rule where (select name from `+refRows("system_event_rule", ref)+` x
			where x.`+catalogRefCol(ref)+` = $1) = any(explains) order by id for no key update`, ref); err != nil {
		return nil, fmt.Errorf("storage: hold the rules explaining %s: %w", ref, err)
	}
	before, err := lockMutableSystemEventRule(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update system_event_rule set name = $2, updated_at = clock_timestamp() where id = $1::uuid`, before.ID, newName); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrSystemEventRuleExists
		}
		return nil, fmt.Errorf("storage: rename system event rule %s: %w", before.Name, err)
	}
	if _, err := tx.Exec(ctx, `update system_event_rule set explains = array_replace(explains, $1, $2)
		where $1 = any(explains) and id <> $3::uuid`, before.Name, newName, before.ID); err != nil {
		return nil, fmt.Errorf("storage: follow rename of system event rule %s: %w", before.Name, err)
	}
	out, err := getSystemEventRule(ctx, tx, before.ID, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "system_event_rule", out.ID, before, out); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename system event rule: %w", err)
	}
	return out, nil
}
