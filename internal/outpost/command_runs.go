package outpost

import (
	"slices"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// commandRunsOf is what m lists, nil for no manager.
func commandRunsOf(m *sessionManager) *commandRuns {
	if m == nil {
		return nil
	}
	return m.runs
}

// commandRuns is the commands this outpost ran that a reading may still
// confirm (#4335). Each reading is sent with the ids of those it had run
// before the reading started, which is how the server knows a reading was
// taken after a command without comparing two clocks. A command is listed for
// what was left of its settle window when it was handed over, counted on this
// outpost's clock. The command loop writes it while the lanes and the held
// sessions read it. A nil one lists nothing.
type commandRuns struct {
	mu   sync.Mutex
	runs map[int64]commandRun
	now  func() time.Time
}

type commandRun struct {
	until time.Time
	// done says the run is over; until then it is being sent.
	done bool
}

func newCommandRuns() *commandRuns {
	return &commandRuns{runs: map[int64]commandRun{}, now: time.Now}
}

// sending notes a command about to be sent.
func (r *commandRuns) sending(id, settleMs int64) { r.note(id, settleMs, false) }

// ran notes a command that ran, or may have.
func (r *commandRuns) ran(id, settleMs int64) { r.note(id, settleMs, true) }

func (r *commandRuns) note(id, settleMs int64, done bool) {
	if r == nil || settleMs <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[id] = commandRun{until: r.now().Add(time.Duration(settleMs) * time.Millisecond), done: done}
}

// refused forgets a command that did not run.
func (r *commandRuns) refused(id int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, id)
}

// relist notes the commands this outpost ran before it started, as the server
// hands them back.
func (r *commandRuns) relist(ran []collection.CommandRun) {
	for _, c := range ran {
		r.ran(c.ID, c.SettleMs)
	}
}

// beforeRead is the commands run by now, for a reading about to start.
func (r *commandRuns) beforeRead() []int64 { return r.list(false) }

// beforePush is beforeRead for a value a component pushed. A command still
// being sent counts too: the change it makes can arrive before its answer.
func (r *commandRuns) beforePush() []int64 { return r.list(true) }

func (r *commandRuns) list(sending bool) []int64 {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var ids []int64
	for id, c := range r.runs {
		switch {
		case !now.Before(c.until):
			delete(r.runs, id)
		case c.done || sending:
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
