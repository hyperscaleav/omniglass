package platformmetric

import (
	"cmp"
	"slices"
	"sync"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// DefaultCostTop is how many rows (the costliest) a window's cost
// attribution flushes by name; the rest roll up per group (ruled for
// per-rule cost, #3281).
const DefaultCostTop = 200

// Costs is an in-memory aggregator of what one thing costs per use over a
// window (#3281): per row (a rule, a driver task) a count of uses and the
// amount they took together (seconds of evaluation, samples returned), under
// a group (the rule's kind, the task's transport). A window can hold every
// row at once, so its flush names only the limit costliest by total amount,
// as platform metrics with the row's id as the instance, and rolls the long
// tail up per group: a series per row would be a series per rule.
type Costs struct {
	mu    sync.Mutex
	limit int
	rows  map[string]*costRow
}

type costRow struct {
	group  string
	n      int64
	amount float64
}

// NewCosts is an aggregator flushing at most limit rows by name; zero or less
// is DefaultCostTop.
func NewCosts(limit int) *Costs {
	if limit <= 0 {
		limit = DefaultCostTop
	}
	return &Costs{limit: limit, rows: map[string]*costRow{}}
}

// Add books n uses of the row id, in group, that took amount between them.
// A nil aggregator takes nothing, so a server built without one (a fixture)
// instruments as a no-op.
func (c *Costs) Add(group, id string, n int64, amount float64) {
	if c == nil || n <= 0 {
		return
	}
	c.mu.Lock()
	r := c.rows[id]
	if r == nil {
		r = &costRow{group: group}
		c.rows[id] = r
	}
	r.n += n
	r.amount += amount
	c.mu.Unlock()
}

// CostRow is one row's window: its uses and the amount they took.
type CostRow struct {
	ID, Group string
	N         int64
	Amount    float64
}

// Mean is the amount one use took, 0 for a row never used.
func (r CostRow) Mean() float64 {
	if r.N == 0 {
		return 0
	}
	return r.Amount / float64(r.N)
}

// CostFigures is a closed window: the costliest rows by total amount, in
// that order, and the rest summed per group (ID is the group's name).
type CostFigures struct {
	Top  []CostRow
	Tail []CostRow
}

// Take closes the window and starts the next empty.
func (c *Costs) Take() CostFigures {
	if c == nil {
		return CostFigures{}
	}
	c.mu.Lock()
	rows := c.rows
	c.rows = make(map[string]*costRow, len(rows))
	limit := c.limit
	c.mu.Unlock()
	all := make([]CostRow, 0, len(rows))
	for id, r := range rows {
		all = append(all, CostRow{ID: id, Group: r.group, N: r.n, Amount: r.amount})
	}
	slices.SortFunc(all, func(a, b CostRow) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.ID, b.ID))
	})
	var f CostFigures
	if len(all) <= limit {
		f.Top = all
		return f
	}
	f.Top = all[:limit]
	tail := map[string]*CostRow{}
	for _, r := range all[limit:] {
		t := tail[r.Group]
		if t == nil {
			t = &CostRow{ID: r.Group, Group: r.Group}
			tail[r.Group] = t
		}
		t.N += r.N
		t.Amount += r.Amount
	}
	for _, t := range tail {
		f.Tail = append(f.Tail, *t)
	}
	slices.SortFunc(f.Tail, func(a, b CostRow) int { return cmp.Compare(a.ID, b.ID) })
	return f
}

// CostKeys name the four figures a flush writes: a named row's mean and its
// uses, and a group's tail mean and uses.
type CostKeys struct {
	Mean, Count, TailMean, TailCount string
}

// Write records the window's figures: each named row's mean (times scale, to
// turn seconds into ms) and uses at its id, each group's tail the same at the
// group's name.
func (f CostFigures) Write(rec *Recorder, k CostKeys, scale float64) {
	for _, r := range f.Top {
		rec.Gauge(k.Mean, r.ID, r.Mean()*scale)
		rec.Gauge(k.Count, r.ID, float64(r.N))
	}
	for _, r := range f.Tail {
		rec.Gauge(k.TailMean, r.ID, r.Mean()*scale)
		rec.Gauge(k.TailCount, r.ID, float64(r.N))
	}
}

// TaskCostKeys are the figures a driver task's polls are written as: the
// mean samples one poll returned and the polls, the tail per transport.
var TaskCostKeys = CostKeys{
	Mean: writerclass.TaskPollSamples, Count: writerclass.TaskPollCount,
	TailMean: writerclass.TaskTailPollSamples, TailCount: writerclass.TaskTailPollCount,
}
