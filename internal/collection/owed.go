package collection

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// Answers still owed (#4253). A line protocol's answer need not say which
// line it answers. So when an exchange gives up having heard nothing, the
// connection remembers the shape of the answer still on its way. The next line
// that shape could have drawn may be that late answer, so the exchange in
// flight holds it and waits one more timeout for another, which is then
// certainly its own. With no other, a held success is taken (a lost answer
// must not cost more than this exchange) and a held refusal proves nothing:
// the exchange is unanswered. Either way the quiet ends the doubt.
//
// A line that hears nothing twice running is one the component ignores, and
// leaves nothing owed until it is answered.
//
// The whole rule, for a shaped request (owed_table_integration_test.go walks
// it on tcp, telnet, udp and websocket). "Owes" is what is owed afterwards
// for the line this exchange sent; "unsure" is unanswered, quoting the line.
//
//	it holds      ended by          it returns               owes
//	nothing       its own answer    the answer or refusal    nothing
//	nothing       quiet (timeout)   unanswered               one per send (1)
//	nothing       hang-up           unanswered               nothing (2)
//	nothing       cancel            unanswered               one per send
//	a success     a second line     the second line          nothing
//	a refusal     a second line     the second line          nothing
//	a success     quiet (timeout)   the held success         nothing
//	a refusal     quiet (timeout)   unsure                   nothing
//	a success     hang-up           the held success (3)     nothing (2)
//	a refusal     hang-up           unsure                   nothing (2)
//	a success     cancel            the held success (3)     one per send
//	a refusal     cancel            unsure                   one per send
//	a terminal    any of these      the terminal refusal,    session refused
//	line                            unanswered
//
// (1) None if the line heard nothing the time before too.
// (2) A new connection owes nothing; a udp socket that moves forgets it all.
// (3) Cut short, so the line was not given the time to prove it another's.
//
// A second line that could itself be owed is held in the first one's place. A
// request with an any-line shape, or none, holds nothing.

// owedWindow is how many of its own timeouts a given-up exchange's answer is
// waited for. Past it the answer is taken as never coming.
const owedWindow = 2

// silentMax bounds the lines remembered as unanswered.
const silentMax = 64

type owedAnswers struct {
	mu   sync.Mutex
	owed []owedAnswer
	// silent holds the lines whose last exchange heard nothing.
	silent map[string]bool
}

type owedAnswer struct {
	ask   string
	reply *driver.Reply
	until time.Time
}

// heldAnswer is a line that may be an earlier exchange's answer, and the line
// that exchange sent.
type heldAnswer struct {
	line    string
	refused bool
	owedTo  string
	at      time.Time
	// earlier are the lines held before this one, each shown to be another's.
	earlier []string
}

// lines is every line an exchange held.
func (h *heldAnswer) lines() []string {
	if h == nil {
		return nil
	}
	return append(slices.Clip(h.earlier), h.line)
}

// cutShort is what an exchange makes of its held line when its connection or
// its caller ends before the wait does. ok is false when it holds none.
func cutShort(held *atomic.Pointer[heldAnswer], target, request string) (line string, err error, ok bool) {
	h := held.Load()
	switch {
	case h == nil:
		return "", nil, false
	case h.refused:
		return "", &unsureAnswer{target: target, request: request, line: h.line}, true
	}
	return h.line, nil, true
}

// add records answers owed to a line until the given time.
func (o *owedAnswers) add(ask string, reply *driver.Reply, sends int, until time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.addLocked(ask, reply, sends, until)
}

func (o *owedAnswers) addLocked(ask string, reply *driver.Reply, sends int, until time.Time) {
	// A silent component sends no line for take to prune on.
	now := time.Now()
	o.owed = slices.DeleteFunc(o.owed, func(a owedAnswer) bool { return now.After(a.until) })
	for range sends {
		o.owed = append(o.owed, owedAnswer{ask: ask, reply: reply, until: until})
	}
}

// take pays off the oldest owed answer the line could be, and returns the line
// it was owed to. With no exchange waiting, the line is certainly that answer.
func (o *owedAnswers) take(line string, waiting bool) (owedTo string, paid bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	kept := o.owed[:0]
	for _, a := range o.owed {
		switch {
		case now.After(a.until):
		case !paid && (a.reply.Accepts(line) || a.reply.Fails(line)):
			owedTo, paid = a.ask, true
		default:
			kept = append(kept, a)
		}
	}
	o.owed = kept
	if paid && !waiting {
		delete(o.silent, owedTo)
	}
	return owedTo, paid
}

// answered records that a line the component was sent has been answered.
func (o *owedAnswers) answered(ask string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.silent, ask)
}

// forget drops what is owed: the other end is not the one that owed it, or a
// whole timeout has passed with nothing more.
func (o *owedAnswers) forget() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.owed = nil
}

// hold keeps the line for the exchange when it may be an earlier one's, and
// reports whether it did. An AnyLine ask takes whatever comes, so it holds
// nothing. Nor does an ask with no shape, which cannot tell one line from
// another: it takes the line and the debt stays, since its own may still be
// coming.
func (o *owedAnswers) hold(ask string, held *atomic.Pointer[heldAnswer], reply *driver.Reply, line string, claimed bool, owedTo string, owed, resent bool, timeout time.Duration) bool {
	if reply.IsAny() {
		o.answered(ask)
		return false
	}
	if reply == nil {
		if !claimed {
			o.answered(ask)
			if owed {
				o.add(owedTo, nil, 1, time.Now().Add(owedWindow*timeout))
			}
		}
		return false
	}
	refused := !reply.Accepts(line)
	if refused && (claimed || !reply.Fails(line)) {
		// It cannot be this line's, so it is the one it paid off.
		if owed {
			o.answered(owedTo)
		}
		return false
	}
	// A second line shows the first was the earlier exchange's, unless this
	// one was sent twice and may have been answered twice.
	if prev := held.Load(); prev != nil && !resent {
		o.answered(prev.owedTo)
	}
	if !owed {
		o.answered(ask)
		return false
	}
	held.Store(&heldAnswer{line: line, refused: refused, owedTo: owedTo, at: time.Now(), earlier: held.Load().lines()})
	return true
}

// giveUp settles an exchange that waited as long as it will. Holding a line,
// it returns it and whether it is a success to take; nothing else is owed
// after so long a quiet. Having heard nothing, each of its sends may still be
// answered, unless the component ignored this line the last time too.
func (o *owedAnswers) giveUp(ask string, held *atomic.Pointer[heldAnswer], reply *driver.Reply, sends int, timeout time.Duration) (line string, holding, success bool) {
	if h := held.Load(); h != nil {
		o.forget()
		o.answered(ask) // the component spoke, so it does not ignore this line
		return h.line, true, !h.refused
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.silent[ask] {
		o.owed = slices.DeleteFunc(o.owed, func(a owedAnswer) bool { return a.ask == ask })
		return "", false, false
	}
	if o.silent == nil || len(o.silent) >= silentMax {
		o.silent = map[string]bool{}
	}
	o.silent[ask] = true
	o.addLocked(ask, reply, sends, time.Now().Add(owedWindow*timeout))
	return "", false, false
}

// abandon records what an exchange its caller gave up on may still be sent: it
// did not wait long enough to learn anything.
func (o *owedAnswers) abandon(ask string, reply *driver.Reply, sends int, timeout time.Duration) {
	o.add(ask, reply, sends, time.Now().Add(owedWindow*timeout))
}

// unsureAnswer is an exchange whose only line may answer an earlier one: the
// component spoke, and nobody can say to which. It reads as a timeout, and as
// an answer that never came.
type unsureAnswer struct {
	target, request, line string
}

func (e *unsureAnswer) Error() string {
	// The line is kept whole for the terminal rules, and shortened here.
	return fmt.Sprintf("collection: %s: %q drew %q, which may answer an earlier line", e.target, e.request, snippet([]byte(e.line), nil))
}
func (e *unsureAnswer) Unwrap() error    { return ErrNoAnswer }
func (e *unsureAnswer) answerLost() bool { return true }
func (e *unsureAnswer) Timeout() bool    { return true }
func (e *unsureAnswer) Temporary() bool  { return true }
