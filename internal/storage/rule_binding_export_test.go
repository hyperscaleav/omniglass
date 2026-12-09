package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// ExportBindRule binds a rule as CreateEventRuleBinding does, with every
// scope and no fit check: a test's rule on a key no contract declares.
func ExportBindRule(ctx context.Context, p *PG, rule string, spec EventRuleBindingSpec) error {
	all := scope.Set{All: true}
	spec.VariableRead = all
	_, err := p.createBinding(ctx, "", rule, spec, all, all, false)
	return err
}

// ExportBindEveryProduct binds a rule to every product, as a selector naming
// nothing (every component) did before bindings (#3252), rebinding every
// component in one write.
func ExportBindEveryProduct(ctx context.Context, p *PG, rule string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := lockBoundRule(ctx, tx, rule)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `select id::text from component order by id`)
	if err != nil {
		return err
	}
	comps, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	before, err := readRuleBindingsOf(ctx, tx, r.ID, comps)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `insert into component_event_rule_binding (rule_id, product_id)
		select $1::uuid, p.id from product p on conflict (rule_id, product_id) where product_id is not null do nothing`, r.ID); err != nil {
		return fmt.Errorf("bind %s everywhere: %w", rule, err)
	}
	if err := p.settleBindingWrite(ctx, tx, "", r, comps, before); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
