package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A system event rule's live state and its rename (#3333), as every other
// rule kind has them: what it holds now, on the systems a caller may read,
// and a move of its name that leaves everything holding its uuid in place.

// SystemRuleMember is one read slot of a fill a system event rule holds, or
// one thing its alarm names: the slot (empty for a member in none), and its
// member by uuid and name, a component or a child system
// (#3657), the member left out when the caller may not read it.
type SystemRuleMember struct {
	Slot          string
	ComponentID   string
	ComponentName string
	SystemID      string
	SystemName    string
}

// SystemRuleFiring is one fill a system event rule is firing on: the system,
// the fill's members (none for a rule that reads the whole system), since it
// fired there.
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
	// InputsCapturedAt is the time of the newest member sample the streak was
	// written on, and InputsChangedAt when an input last moved (#3363).
	InputsCapturedAt, InputsChangedAt *time.Time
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
// visible system read admits, a fill's components named only within compRead
// and its child systems within visible.
func (p *PG) SystemEventRuleState(ctx context.Context, ref string, visible, compRead scope.Set) (*SystemEventRuleLive, error) {
	r, err := getSystemEventRule(ctx, p.pool, ref, false)
	if err != nil {
		return nil, err
	}
	out := &SystemEventRuleLive{Firings: []SystemRuleFiring{}, Open: []SystemRuleOpenAlarm{}, Pending: []SystemRuleStreak{}, CriteriaError: r.CriteriaError}
	f := newReadFilter(systemTable, visible, 2)
	args := append([]any{r.ID}, f.Args...)
	members := newMemberNamer(memberRead{compRead, visible})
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
	if err := read(`select a.id::text, a.system_id::text, s.name, a.dedup_key, a.severity, a.raised_at,
			coalesce((select string_agg(x.slot_name || '=' || coalesce(x.component_id, x.child_system_id)::text, ',' order by x.slot_name, x.id) from alarm_slot x
				where x.alarm_id = a.id and coalesce(x.component_id, x.child_system_id) is not null), ''),
			coalesce((select string_agg(x.slot_name || '=', ',' order by x.slot_name) from alarm_slot x
				where x.alarm_id = a.id and coalesce(x.component_id, x.child_system_id) is null and x.slot_name <> ''), '')
		from alarm a join system s on s.id = a.system_id
		where a.system_event_rule_id = $1::uuid and a.cleared_at is null and `+f.Pred("a.system_id")+` order by a.raised_at, a.id`, "open alarms", func(row pgx.Row) error {
		var o SystemRuleOpenAlarm
		var dedup, named, alone string
		if err := row.Scan(&o.AlarmID, &o.SystemID, &o.SystemName, &dedup, &o.Severity, &o.RaisedAt, &named, &alone); err != nil {
			return err
		}
		// An alarm about the whole system has no member in its identity: it
		// reads as the members and slots the alarm names (#3696).
		identity := strings.TrimPrefix(dedup, prefix)
		if identity == "" {
			identity = strings.Trim(named+","+alone, ",")
		}
		o.Members, o.MembersHidden = members.add(identity)
		out.Open = append(out.Open, o)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read(`select x.system_id::text, s.name, x.identity, x.pending, x.since, x.inputs_captured_at, x.inputs_changed_at from system_event_rule_state x join system s on s.id = x.system_id
		where x.rule_id = $1::uuid and `+f.Pred("x.system_id")+` order by x.since, s.name, x.identity`, "streaks", func(row pgx.Row) error {
		var k SystemRuleStreak
		var identity string
		if err := row.Scan(&k.SystemID, &k.SystemName, &identity, &k.Pending, &k.Since, &k.InputsCapturedAt, &k.InputsChangedAt); err != nil {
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
// caller may read in one read and leaves the rest out, counted.
type memberNamer struct {
	read     memberRead
	ids      []string
	names    map[string]string
	children map[string]bool
}

func newMemberNamer(read memberRead) *memberNamer { return &memberNamer{read: read} }

// add reads a fill's identity (slot=member,...) into its members, by uuid.
func (m *memberNamer) add(identity string) ([]SystemRuleMember, int) {
	out := []SystemRuleMember{}
	for _, s := range identitySlots(identity) {
		out = append(out, SystemRuleMember{Slot: s.Slot, ComponentID: s.ComponentID})
		if s.ComponentID != "" {
			m.ids = append(m.ids, s.ComponentID)
		}
	}
	return out, 0
}

func (m *memberNamer) name(ctx context.Context, q querier) error {
	m.names, m.children = map[string]string{}, map[string]bool{}
	if len(m.ids) == 0 {
		return nil
	}
	cf := newNamedReadFilter(componentTable, m.read.components, 2, "vis_comp")
	sf := newNamedReadFilter(systemTable, m.read.systems, 2+len(cf.Args), "vis_sys")
	rows, err := q.Query(ctx, joinReadFilters(cf, sf)+` select id::text, name, false from component where id = any($1::uuid[]) and `+cf.Pred("id")+`
		union all select id::text, name, true from system where id = any($1::uuid[]) and `+sf.Pred("id"),
		append(append([]any{uuidRoots(m.ids)}, cf.Args...), sf.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: name a rule's members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, n string
		var child bool
		if err := rows.Scan(&id, &n, &child); err != nil {
			return err
		}
		m.names[id], m.children[id] = n, child
	}
	return rows.Err()
}

// named keeps the members the caller may read, by name, and counts the
// rest; a slot whose member is hidden is still listed, without the member.
// A slot an alarm names alone has no member, so none is hidden.
func (m *memberNamer) named(ms []SystemRuleMember) ([]SystemRuleMember, int) {
	hidden := 0
	for i := range ms {
		id := ms[i].ComponentID
		if id == "" {
			continue
		}
		if n, ok := m.names[id]; ok {
			if m.children[id] {
				ms[i].ComponentID, ms[i].SystemID, ms[i].SystemName = "", id, n
			} else {
				ms[i].ComponentName = n
			}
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
	for {
		out, err := retryDeadlock(ctx, func() (*SystemEventRule, error) { return p.renameSystemEventRule(ctx, actorID, ref, newName) })
		if !errors.Is(err, errSystemRuleNameMoved) || ctx.Err() != nil {
			return out, err
		}
	}
}

// errSystemRuleNameMoved is a rename whose rule another rename moved between
// reading its name and locking it: the rename runs again from the new name.
var errSystemRuleNameMoved = errors.New("storage: the rule was renamed meanwhile")

// renameSystemEventRule is one attempt of RenameSystemEventRule.
func (p *PG) renameSystemEventRule(ctx context.Context, actorID, ref, newName string) (*SystemEventRule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Its old name and its new, exclusive, before any other lock
	// (lockSystemRuleNames): a write adding the old name to an explains
	// waits for the rename and then finds it gone, or commits first and the
	// rewrite below sees it. Then the rule's evaluating lock and its row
	// (lockMutableSystemEventRule), and the explains it rewrites under them.
	var oldName string
	err = tx.QueryRow(ctx, `select x.name from `+refRows("system_event_rule", ref)+` x where x.`+catalogRefCol(ref)+` = $1`, ref).Scan(&oldName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSystemEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: resolve system event rule %s: %w", ref, err)
	}
	if err := lockSystemRuleNames(ctx, tx, true, oldName, newName); err != nil {
		return nil, err
	}
	before, err := lockMutableSystemEventRule(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	if before.Name != oldName {
		return nil, errSystemRuleNameMoved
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
