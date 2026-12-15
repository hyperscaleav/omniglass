package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A standard created from a template (#827, ADR-0827): a standard written whole from a
// template, in one transaction. What it writes is an ordinary operator-owned
// standard (official false) with its choices, slots, contract lines and map,
// exactly what the standard's own routes would write piece by piece, and
// nothing that points back at the template: the template's name is recorded
// in the one audit row and nowhere else, so a release can rewrite the
// template without touching the standard.

// ErrTemplateParentMissing is a variant created before its parent: the standard
// it would hang off does not exist. Chains are not created in one call, so the
// parent is created first.
var ErrTemplateParentMissing = errors.New("storage: the standard a variant hangs off does not exist")

// StandardFromTemplate is a whole standard to write. It names everything by value
// (types, products, properties and metrics by name, a slot's alternate by
// choice and alternate name), so the caller resolves nothing.
type StandardFromTemplate struct {
	// Template is the template this standard is created from, recorded in the audit
	// detail only.
	Template string
	Name     string
	Label    string
	// Parent is the standard a variant hangs off, by name or uuid; empty for
	// none. It must exist (ErrTemplateParentMissing).
	Parent     string
	Choices    []SlotChoiceSpec
	Slots      []TemplateSlot
	Properties []StandardPropertySpec
	Metrics    []StandardMetricSpec
	// Map is the layout declaration, nil for none.
	Map json.RawMessage
	// Rules are the system event rules bound to it (#3210, #3253), each a
	// catalog rule held to its slots; a rule another names in its explains
	// comes first.
	Rules []SystemEventRuleSpec
	// RuleCreate and SystemUpdate are the caller's rule:create and
	// system:update scopes. Rules are written into the catalog and bound to
	// the standard, what the rule and binding routes write, so a template
	// that carries any takes what those writes take: an all-scope grant of
	// each (ErrSystemEventRuleForbidden otherwise). A template with no rules
	// reads neither.
	RuleCreate, SystemUpdate scope.Set
}

// TemplateSlot is one slot of a standard created from a template. Choice and Alternate name the alternate a
// slot joins, both or neither; the spec's AlternateID is ignored.
type TemplateSlot struct {
	SystemSlotSpec
	Choice    string
	Alternate string
}

// standardFromTemplateAudit is the audit image of a standard created from a template: the standard as written, the
// template it came from, and what the template declared on it.
type standardFromTemplateAudit struct {
	*Standard
	Template   string   `json:"from_template"`
	Choices    []string `json:"choices,omitempty"`
	Slots      []string `json:"slots"`
	Properties []string `json:"properties,omitempty"`
	Metrics    []string `json:"metrics,omitempty"`
	Rules      []string `json:"rules,omitempty"`
}

// CreateStandardFromTemplate writes f as one standard, audited once as a create carrying from_template, the
// template. Refusals: an illegal name is the name rule's error; a taken name
// is ErrTypeExists; a missing parent is ErrTemplateParentMissing; a slot, type,
// product, property or metric that does not resolve is the error its own
// route would give (ErrSlotRefNotFound, ErrPropertyTypeNotFound,
// ErrMetricTypeNotFound); an invalid map is ErrStandardMapInvalid; rules
// without an all-scope rule:create and system:update are
// ErrSystemEventRuleForbidden. Nothing lands on a refusal.
func (p *PG) CreateStandardFromTemplate(ctx context.Context, actorID string, f StandardFromTemplate) (*Standard, error) {
	// Retried whole on a deadlock abort (retryDeadlock): each attempt is its
	// own transaction, and nothing it does outside one is repeated.
	return retryDeadlock(ctx, func() (*Standard, error) {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, fmt.Errorf("storage: begin create standard from template: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		created, err := p.createStandardFromTemplateTx(ctx, tx, actorID, f)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("storage: commit create standard from template: %w", err)
		}
		return created, nil
	})
}

// createStandardFromTemplateTx is CreateStandardFromTemplate inside the caller's transaction: the write a
// standard route and a system created from a template (CreatePlan)
// share.
func (p *PG) createStandardFromTemplateTx(ctx context.Context, tx pgx.Tx, actorID string, f StandardFromTemplate) (*Standard, error) {
	if err := ValidateName("standard", f.Name); err != nil {
		return nil, err
	}
	if len(f.Rules) > 0 && (!f.RuleCreate.All || !f.SystemUpdate.All) {
		return nil, ErrSystemEventRuleForbidden
	}
	if err := validateStandardMap(f.Map); err != nil {
		return nil, err
	}
	// First, before any other lock: see slotNameLockKey. The slots below are
	// written on a standard no system conforms to yet, so no name can
	// collide, but the lock order is every slot write's.
	if err := lockSlotNames(ctx, tx); err != nil {
		return nil, err
	}
	// Then the names its rules' explains name, shared (lockSystemRuleNames),
	// before any lock a rule write takes.
	var explained []string
	for _, r := range f.Rules {
		explained = append(explained, r.Explains...)
	}
	if err := lockSystemRuleNames(ctx, tx, false, explained...); err != nil {
		return nil, err
	}

	var parent *string
	if f.Parent != "" {
		var id string
		err := tx.QueryRow(ctx, `select id from `+refRows("standard", f.Parent)+` standard where `+catalogRefCol(f.Parent)+` = $1`, f.Parent).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: %q", ErrTemplateParentMissing, f.Parent)
		}
		if err != nil {
			return nil, fmt.Errorf("storage: resolve the template parent %q: %w", f.Parent, err)
		}
		parent = &id
	}
	var mapArg any
	if len(f.Map) > 0 && string(f.Map) != "null" {
		mapArg = []byte(f.Map)
	}
	created, err := scanStandard(tx.QueryRow(ctx, `
		insert into standard (name, official, label, parent_standard_id, map)
		values ($1, false, $2, $3, $4)
		returning `+standardCols,
		f.Name, labelOrNull(f.Label), parent, mapArg))
	if err != nil {
		return nil, mapStandardWriteErr(err)
	}

	audit := standardFromTemplateAudit{Standard: created, Template: f.Template, Slots: []string{}}
	alts := map[string]string{}
	for _, c := range f.Choices {
		ids, err := templateChoice(ctx, tx, created.ID, c)
		if err != nil {
			return nil, err
		}
		for name, id := range ids {
			alts[c.Name+"/"+name] = id
		}
		audit.Choices = append(audit.Choices, c.Name)
	}
	for _, r := range f.Slots {
		if err := templateSlot(ctx, tx, created.ID, r, alts); err != nil {
			return nil, err
		}
		audit.Slots = append(audit.Slots, r.Name)
	}
	for _, l := range f.Properties {
		if _, err := upsertStandardPropertyRow(ctx, tx, created.ID, l); err != nil {
			return nil, err
		}
		audit.Properties = append(audit.Properties, l.PropertyTypeName)
	}
	for _, l := range f.Metrics {
		if _, err := upsertStandardMetricRow(ctx, tx, created.ID, l); err != nil {
			return nil, err
		}
		audit.Metrics = append(audit.Metrics, l.MetricTypeName)
	}
	// The rules after the slots they read, an explained rule before the one
	// that names it. Each is a catalog rule bound to the standard: one the
	// catalog already holds with the same definition (a sibling template's)
	// is bound as it is; a name held by a different rule takes the
	// standard's name, <standard>-<rule>, as the migration names a clash.
	ordered := append([]SystemEventRuleSpec(nil), f.Rules...)
	sort.SliceStable(ordered, func(i, j int) bool { return len(ordered[i].Explains) == 0 && len(ordered[j].Explains) > 0 })
	names := map[string]string{}
	var ruleIDs []string
	for _, spec := range ordered {
		// A copy: the spec's list is the caller's (a template catalog shared
		// by every creation in the process), never rewritten in place.
		explains := make([]string, len(spec.Explains))
		for i, e := range spec.Explains {
			explains[i] = e
			if n, ok := names[e]; ok {
				explains[i] = n
			}
		}
		if spec.Explains != nil {
			spec.Explains = explains
		}
		// A name that resolved to a reused rule of another name is locked
		// here, outside the sorted name order of the top: a rename holding
		// that name and waiting on one this transaction holds shared closes
		// a cycle. Postgres aborts one side as a deadlock; the start is
		// retried whole (CreateStandardFromTemplate).
		if err := lockSystemRuleNames(ctx, tx, false, spec.Explains...); err != nil {
			return nil, err
		}
		id, name, err := p.templateRuleTx(ctx, tx, actorID, created, spec)
		if err != nil {
			return nil, fmt.Errorf("standard rule %s: %w", spec.Name, err)
		}
		names[spec.Name] = name
		ruleIDs = append(ruleIDs, id)
		audit.Rules = append(audit.Rules, name)
	}
	// Every rule's evaluating lock exclusive, in id order, before any is
	// bound (evaluateSystemRules' lock order): a reused rule may be held
	// shared by an evaluation elsewhere. The standard's own row, which a
	// binding takes first, is this transaction's alone until it commits.
	sort.Strings(ruleIDs)
	for _, id := range slices.Compact(ruleIDs) {
		if err := lockAdvisory(ctx, tx, systemRuleLockKey(id)); err != nil {
			return nil, err
		}
	}
	for _, id := range slices.Compact(ruleIDs) {
		if _, err := p.createSystemBindingTx(ctx, tx, actorID, id, SystemEventRuleBindingSpec{Standard: created.ID, VariableRead: scope.Set{All: true}}, scope.Set{All: true}, scope.Set{All: true}, scope.Set{All: true}); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "standard", created.ID, nil, audit); err != nil {
		return nil, err
	}
	return created, nil
}

// templateChoice writes one choice and its alternates on a fresh standard,
// positions in declaration order, and returns the alternate ids by name.
func templateChoice(ctx context.Context, tx pgx.Tx, standardID string, c SlotChoiceSpec) (map[string]string, error) {
	if err := ValidateName("slot_choice", c.Name); err != nil {
		return nil, err
	}
	var choiceID string
	if err := tx.QueryRow(ctx, `
		insert into slot_choice (owner_kind, standard_id, name, label)
		values ('standard', $1, $2, $3) returning id`,
		standardID, c.Name, labelOrNull(c.Label)).Scan(&choiceID); err != nil {
		return nil, mapSlotWriteErr(err)
	}
	out := make(map[string]string, len(c.Alternates))
	for i, a := range c.Alternates {
		if err := ValidateName("choice_alternate", a.Name); err != nil {
			return nil, err
		}
		var id string
		if err := tx.QueryRow(ctx, `
			insert into choice_alternate (choice_id, owner_kind, standard_id, system_id, name, label, position)
			select rc.id, rc.owner_kind, rc.standard_id, rc.system_id, $2, $3, $4
			from slot_choice rc where rc.id = $1
			returning id`, choiceID, a.Name, labelOrNull(a.Label), i+1).Scan(&id); err != nil {
			return nil, mapSlotWriteErr(err)
		}
		out[a.Name] = id
	}
	return out, nil
}

// templateSlot writes one slot and its typed slot on a fresh standard. A type or
// product the catalogs lack is ErrSlotRefNotFound, as SetSystemSlot gives.
func templateSlot(ctx context.Context, tx pgx.Tx, standardID string, r TemplateSlot, alts map[string]string) error {
	if err := ValidateName("system_slot", r.Name); err != nil {
		return err
	}
	impact := r.Impact
	if impact == "" {
		impact = "degraded"
	}
	if !slotImpacts[impact] {
		return ErrSlotImpact
	}
	var altID string
	if r.Choice != "" || r.Alternate != "" {
		altID = alts[r.Choice+"/"+r.Alternate]
		if altID == "" {
			return fmt.Errorf("%w: slot %s names choice/alternate %s/%s, which the template does not declare",
				ErrSlotRefNotFound, r.Name, r.Choice, r.Alternate)
		}
	}
	label := r.Label
	if label == "" {
		label = r.Name
	}
	var id string
	if err := tx.QueryRow(ctx, `
		insert into system_slot (owner_kind, standard_id, name, label, quorum, capacity, position_labels, impact, alternate_id, expected_input)
		values ('standard', $1, $2, $3, $4, $5, $6, $7, nullif($8, '')::uuid, nullif($9, ''))
		returning id`,
		standardID, r.Name, label, max(r.Quorum, 1), r.Capacity, normalizePositionLabels(r.PositionLabels), impact, altID, r.ExpectedInput).Scan(&id); err != nil {
		return mapSlotWriteErr(err)
	}
	return insertSeededGuard(ctx, tx, id, r.AcceptedTypes, r.PinnedProducts)
}

// templateRuleTx resolves one of a template's rules to the catalog rule the
// standard it creates is bound to, returning its id and name: a local rule of
// the same definition, named as the template names it or as another
// standard's copy of it (<standard>-<rule>), as it is; else the rule is
// created, under the template's name when it is free, else under the first
// of <standard>-<rule>, <standard>-<rule>-2, ... that is.
func (p *PG) templateRuleTx(ctx context.Context, tx pgx.Tx, actorID string, std *Standard, spec SystemEventRuleSpec) (string, string, error) {
	want := SystemEventRule{Namespace: NamespaceLocal, Name: spec.Name, Enabled: true}
	applySystemEventRuleSpec(&want, spec)
	rows, err := tx.Query(ctx, `select `+systemEventRuleCols+` from system_event_rule r
		where r.namespace = 'local' and (r.name = $1 or r.name like '%-' || $1 or r.name like '%-' || $1 || '-%')
		order by r.name = $1 desc, r.created_at, r.id`, spec.Name)
	if err != nil {
		return "", "", fmt.Errorf("storage: template rule %s: %w", spec.Name, err)
	}
	held, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRule, error) {
		r, err := scanSystemEventRule(row)
		if err != nil {
			return SystemEventRule{}, err
		}
		return *r, nil
	})
	if err != nil {
		return "", "", fmt.Errorf("storage: template rule %s: %w", spec.Name, err)
	}
	for _, h := range held {
		if sameSystemRuleDefinition(h, want) {
			return h.ID, h.Name, nil
		}
	}
	name, err := freeRuleName(ctx, tx, spec.Name, std.Name+"-"+spec.Name)
	if err != nil {
		return "", "", err
	}
	spec.Name = name
	// A template's rules ship with it, so the caller who instantiates it
	// writes none of their criteria.
	all := scope.Set{All: true}
	spec.VariableRead, spec.ComponentRead, spec.SystemRead = all, all, all
	r, err := p.createSystemEventRuleTx(ctx, tx, actorID, spec)
	if err != nil {
		return "", "", err
	}
	return r.ID, r.Name, nil
}

// freeRuleName is the first name of want, then fallback, fallback-2,
// fallback-3, ... that no rule of the local namespace holds.
func freeRuleName(ctx context.Context, q querier, want, fallback string) (string, error) {
	for i := 0; ; i++ {
		name := want
		switch {
		case i == 1:
			name = fallback
		case i > 1:
			name = fmt.Sprintf("%s-%d", fallback, i)
		}
		var taken bool
		if err := q.QueryRow(ctx, `select exists (select 1 from system_event_rule where namespace = 'local' and name = $1)`, name).Scan(&taken); err != nil {
			return "", fmt.Errorf("storage: rule name %s: %w", name, err)
		}
		if !taken {
			return name, nil
		}
	}
}

// sameSystemRuleDefinition reports whether two rules evaluate and write the
// same: what a template's rule must match to reuse a catalog rule.
func sameSystemRuleDefinition(a, b SystemEventRule) bool {
	return a.Label == b.Label && a.Description == b.Description && a.FireCriteria == b.FireCriteria &&
		a.ClearCriteria == b.ClearCriteria && a.FireSustain == b.FireSustain && a.ClearSustain == b.ClearSustain &&
		a.Severity == b.Severity && a.FireEventType == b.FireEventType && a.ClearEventType == b.ClearEventType &&
		a.Message == b.Message && a.Enabled == b.Enabled && slices.Equal(a.Explains, b.Explains)
}
