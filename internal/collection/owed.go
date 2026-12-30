package collection

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// Answers still owed (#4253). A line protocol's answer need not say which
// line it answers. So when an exchange gives up, the connection remembers the
// shape of the answer still on its way. The next line that shape could have
// drawn may be that late answer, so the exchange in flight holds it and waits
// for another, which is then certainly its own. With no other by its timeout,
// a held success is taken (a lost datagram must not cost the next exchange),
// but a held refusal proves nothing: the exchange is unanswered, not refused.

// owedWindow is how many of its own timeouts a given-up exchange's answer is
// waited for. Past it the answer is taken as never coming.
const owedWindow = 2

type owedAnswers struct {
	mu   sync.Mutex
	owed []owedAnswer
}

type owedAnswer struct {
	reply *driver.Reply
	until time.Time
}

// heldAnswer is a line that may be an earlier exchange's answer, with when
// that debt runs out.
type heldAnswer struct {
	line    string
	refused bool
	until   time.Time
}

// add records one answer owed until the given time.
func (o *owedAnswers) add(reply *driver.Reply, until time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// A silent component sends no line for take to prune on.
	now := time.Now()
	o.owed = slices.DeleteFunc(o.owed, func(a owedAnswer) bool { return now.After(a.until) })
	o.owed = append(o.owed, owedAnswer{reply: reply, until: until})
}

// take pays off the oldest owed answer the line could be. It returns when
// that debt would have run out, and whether there was one.
func (o *owedAnswers) take(line string) (until time.Time, paid bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	kept := o.owed[:0]
	for _, a := range o.owed {
		switch {
		case now.After(a.until):
		case !paid && (a.reply.Accepts(line) || a.reply.Fails(line)):
			until, paid = a.until, true
		default:
			kept = append(kept, a)
		}
	}
	o.owed = kept
	return until, paid
}

// forget drops what is owed: the other end is not the one that owed it.
func (o *owedAnswers) forget() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.owed = nil
}

// hold keeps the line for the ask when it may be an earlier one's, and reports
// whether it did. An AnyLine ask takes whatever comes, so it holds nothing.
// Nor does an ask with no shape, which cannot tell one line from another: it
// takes the line and the debt stays, since its own may still be coming.
func (o *owedAnswers) hold(held *atomic.Pointer[heldAnswer], reply *driver.Reply, line string, claimed, owed bool, until time.Time) bool {
	if !owed || reply.IsAny() {
		return false
	}
	if reply == nil {
		if !claimed {
			o.add(nil, until)
		}
		return false
	}
	refused := !reply.Accepts(line)
	if refused && (claimed || !reply.Fails(line)) {
		return false
	}
	held.Store(&heldAnswer{line: line, refused: refused, until: until})
	return true
}

// giveUp settles what an exchange whose timeout passed still owes, and returns
// the held success it may take, if it has one. An answer of its own may still
// be coming: after a held line that debt runs out when the earlier one would
// have, so one lost answer never chains on forever.
func (o *owedAnswers) giveUp(held *atomic.Pointer[heldAnswer], reply *driver.Reply, timeout time.Duration) (string, bool) {
	h := held.Load()
	if h == nil {
		o.add(reply, time.Now().Add(owedWindow*timeout))
		return "", false
	}
	o.add(reply, h.until)
	return h.line, !h.refused
}
