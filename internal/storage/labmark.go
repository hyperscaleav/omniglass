package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The lab mark (#1195). `omniglass lab` marks the database it creates and
// starts its server in lab mode; a lab and a real deployment then refuse each
// other's database at boot, so lab data never mixes with an operator's and a
// lab's well-known login never fronts real data.
var (
	// ErrLabDatabase is a server outside lab mode refusing a database the lab
	// marked.
	ErrLabDatabase = errors.New("this database belongs to an omniglass lab (it carries the lab mark), " +
		"and a server outside the lab refuses it: lab data is disposable and its login is well known. " +
		"Point OMNIGLASS_DSN at your own database, or run the lab with `omniglass lab run`")
	// ErrNotLabDatabase is a lab-mode server refusing a database that holds
	// data and no mark: a real deployment's.
	ErrNotLabDatabase = errors.New("this database holds data and has no lab mark, so a lab refuses it: " +
		"it looks like a real deployment's, and a lab would sign in to it with a well-known login. " +
		"A lab creates its own database; run `omniglass lab run --fresh` to start one over")
)

// LabState is what a server checks at boot: whether the lab marked the
// database, when, and whether it holds operator data (an owner exists).
type LabState struct {
	Marked    bool
	MarkedAt  time.Time
	HoldsData bool
}

// CheckLabMark is the boot decision, pure: a lab-mode server takes a marked
// database or an empty one (which the lab then marks), and a server outside
// lab mode takes any unmarked database.
func CheckLabMark(labMode, marked, holdsData bool) error {
	switch {
	case !labMode && marked:
		return ErrLabDatabase
	case labMode && !marked && holdsData:
		return ErrNotLabDatabase
	}
	return nil
}

// LabState reads the mark and whether the database holds data. It reads a
// schema of any age, so the lab's seed can judge a database BEFORE it
// migrates it: a table that is not there yet (no lab_mark, no human) reads as
// unmarked or empty, never as an error.
func (p *PG) LabState(ctx context.Context) (LabState, error) {
	var st LabState
	var hasMark, hasPerson bool
	if err := p.pool.QueryRow(ctx, `
		select to_regclass('lab_mark') is not null, to_regclass('person') is not null`).Scan(&hasMark, &hasPerson); err != nil {
		return LabState{}, fmt.Errorf("storage: lab state: %w", err)
	}
	if hasMark {
		var at *time.Time
		if err := p.pool.QueryRow(ctx, `select (select marked_at from lab_mark)`).Scan(&at); err != nil {
			return LabState{}, fmt.Errorf("storage: lab mark: %w", err)
		}
		if at != nil {
			st.Marked, st.MarkedAt = true, *at
		}
	}
	// The platform guest (#3226) is not anyone's data; read through to_jsonb so
	// a database from before its column is judged too.
	if hasPerson {
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from person p where not coalesce((to_jsonb(p)->>'platform_guest')::boolean, false))`).Scan(&st.HoldsData); err != nil {
			return LabState{}, fmt.Errorf("storage: lab state: %w", err)
		}
	}
	return st, nil
}

// MarkLab writes the lab mark. Idempotent: an existing mark is kept.
func (p *PG) MarkLab(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `insert into lab_mark default values on conflict (singleton) do nothing`); err != nil {
		return fmt.Errorf("storage: mark lab: %w", err)
	}
	return nil
}

// LabPlan is the plan a lab was seeded with (#2938): the record a kept lab's
// later run compares, in place of where the learner left the systems. The zero
// value is no record.
type LabPlan struct {
	Scenario string
	Systems  int
	Scene    string
	// Digest is a digest of the plan the seed laid down.
	Digest string
}

// Recorded reports whether the lab carries a plan record.
func (l LabPlan) Recorded() bool { return l.Scenario != "" }

// LabPlan reads the plan the lab was seeded with; the zero LabPlan when the
// lab was marked before the record existed or holds none.
func (p *PG) LabPlan(ctx context.Context) (LabPlan, error) {
	var scenario, scene, digest *string
	var systems *int
	err := p.pool.QueryRow(ctx, `
		select seeded_scenario, seeded_systems, seeded_scene, seeded_plan_digest from lab_mark`).Scan(&scenario, &systems, &scene, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return LabPlan{}, nil
	}
	if err != nil {
		return LabPlan{}, fmt.Errorf("storage: lab plan: %w", err)
	}
	var out LabPlan
	if scenario != nil && systems != nil {
		out = LabPlan{Scenario: *scenario, Systems: *systems}
		if scene != nil {
			out.Scene = *scene
		}
		if digest != nil {
			out.Digest = *digest
		}
	}
	return out, nil
}

// RecordLabPlan writes the plan the lab was seeded with onto its mark,
// marking the database when it is not marked yet. Each seed writes it again,
// so the record names the plan last reconciled.
func (p *PG) RecordLabPlan(ctx context.Context, plan LabPlan) error {
	if _, err := p.pool.Exec(ctx, `
		insert into lab_mark (seeded_scenario, seeded_systems, seeded_scene, seeded_plan_digest)
		values ($1, $2, nullif($3, ''), nullif($4, ''))
		on conflict (singleton) do update set
			seeded_scenario = excluded.seeded_scenario, seeded_systems = excluded.seeded_systems,
			seeded_scene = excluded.seeded_scene, seeded_plan_digest = excluded.seeded_plan_digest`,
		plan.Scenario, plan.Systems, plan.Scene, plan.Digest); err != nil {
		return fmt.Errorf("storage: record lab plan: %w", err)
	}
	return nil
}
