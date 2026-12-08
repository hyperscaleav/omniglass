package storage

import (
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
)

// The writes that move what an evaluator holds in memory (#3340): an
// evaluation candidate that keeps a component's evaluation key (the eval-key map) or
// what an owner was last evaluated at (the owner skip) in memory listens for
// them here. ownersMoved reports the components and systems a move reached
// (a new location, parent or primary system), variableWritten that a variable
// a rule reads was written. A listener hears a move twice: in the moving
// write's transaction, and again once it commits, so a read made between the
// two cannot cache what the write is about to replace.

// evalMove is one write that moved what an evaluator may hold.
type evalMove struct {
	comps, systems []string
	// variables is a variable a rule reads, written: every owner may evaluate
	// differently under it.
	variables bool
	// released is the series whose rule let go of what it held outside an
	// evaluation (an ended instance, a deleted endpoint), every source of each:
	// what they were last evaluated at no longer stands.
	released []seriesMark
}

// evalWatch is the listeners on a PG's moves.
type evalWatch struct {
	mu  sync.Mutex
	fns []func(evalMove)
}

// watchEvalMoves calls fn on every move this process writes from now on.
func (p *PG) watchEvalMoves(fn func(evalMove)) {
	p.evalWatch.mu.Lock()
	defer p.evalWatch.mu.Unlock()
	p.evalWatch.fns = append(p.evalWatch.fns, fn)
}

// evalMoved tells the listeners of m now, and again once tx commits.
func (p *PG) evalMoved(tx pgx.Tx, m evalMove) {
	p.evalWatch.mu.Lock()
	fns := slices.Clone(p.evalWatch.fns)
	p.evalWatch.mu.Unlock()
	if len(fns) == 0 {
		return
	}
	tell := func() {
		for _, fn := range fns {
			fn(m)
		}
	}
	tell()
	if p.changes != nil && tx != nil {
		p.changes.afterCommit(tx.Conn(), tell)
	}
}
