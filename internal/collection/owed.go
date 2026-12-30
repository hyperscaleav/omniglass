package collection

import (
	"sync"
	"time"
)

// A line protocol does not say which line it answers. So a request that ends
// with no answer leaves one owed for two timeouts, and a refusal that arrives
// meanwhile may be that late answer. It is still a refusal, for polls and for
// the terminal rules, but nothing says this request did not run: it is marked
// AnswerLost, so a command reads unanswered and its reading decides (#4253).
//
// The whole rule (TestEveryCellOfTheOwedAnswerRule, on tcp, telnet, udp and
// websocket):
//
//	came back                 owed?  a command reads   owed after
//	a success                 no     done              no
//	a success                 yes    done              still
//	a refusal                 no     refused           no
//	a refusal                 yes    unanswered        again
//	a terminal refusal        no     refused           session refused
//	a terminal refusal        yes    unanswered        session refused
//	nothing, or cancelled     either unanswered        yes
//	hang-up                   either unanswered        no, a new connection
//	a refusal with its id     either refused           unchanged
//
// A udp line sent more than once may be answered more than once, so it leaves
// one owed whatever came back. Its own refusal, and a terminal one, read
// unanswered too, since an earlier send may have run
// (TestEveryCellOfAResentUDPLine):
//
//	came back after a resend  owed?  a command reads   owed after
//	a success                 either done              yes
//	a refusal                 either unanswered        yes
//	a terminal refusal        either unanswered        session refused
//
// Nothing is held, waited for or sent again because an answer is owed. It
// ends only with time, or with a new connection or udp address.
//
// Two limits, on purpose:
//   - A component that always answers later than the timeout has its answers
//     slip by one for good, so a command that ran can read failed with its
//     neighbour's refusal. The timeout must be longer than the component takes.
//   - While refusals keep coming (one refused poll every timeout is enough),
//     one lost answer keeps the doubt open until the connection is replaced. A
//     refused command whose value already matches then reads done.
type owedAnswers struct {
	mu    sync.Mutex
	until time.Time
}

// owedWindow is how many timeouts an answer stays owed.
const owedWindow = 2

// owe records that an answer to something just sent may still come.
func (o *owedAnswers) owe(timeout time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if until := time.Now().Add(owedWindow * timeout); until.After(o.until) {
		o.until = until
	}
}

// forget drops what is owed: the other end is not the one that owed it.
func (o *owedAnswers) forget() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.until = time.Time{}
}

// refusal is the error for a line that refused request. own marks a line that
// carries the request's id, which can be no other's.
func (o *owedAnswers) refusal(request, line string, own bool, timeout time.Duration) error {
	err := &RefusedError{Request: request, Line: line}
	o.mu.Lock()
	doubt := !own && time.Now().Before(o.until)
	o.mu.Unlock()
	if !doubt {
		return err
	}
	// This request's own answer may still be on the way.
	o.owe(timeout)
	err.Earlier = true
	return lostAnswer{err}
}
