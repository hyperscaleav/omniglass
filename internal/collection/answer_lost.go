package collection

import (
	"errors"
	"net/http"
)

// An exchange that fails either never reached the component (or it refused),
// or went out and drew no answer. Only the second leaves open whether a command
// ran (#4253). Each transport marks its errors where it knows which it is.

// AnswerLost reports an error from an exchange whose request went out and whose
// answer never came, so the component may have acted on it. Every other error
// means it did not: never sent, or answered with a failure.
func AnswerLost(err error) bool {
	var a interface{ answerLost() bool }
	return errors.As(err, &a) && a.answerLost()
}

// lostAnswer marks an exchange that failed after its request went out.
type lostAnswer struct{ error }

func (e lostAnswer) Unwrap() error  { return e.error }
func (lostAnswer) answerLost() bool { return true }

// neverSent marks a failure from before the request: a login's own exchange
// going unanswered says nothing about the command behind it.
type neverSent struct{ error }

func (e neverSent) Unwrap() error  { return e.error }
func (neverSent) answerLost() bool { return false }

// lostIf marks err lost when the request had gone out.
func lostIf(sent bool, err error) error {
	if sent {
		return lostAnswer{err}
	}
	return err
}

// A success the outpost could not read (an oversize body) still says the
// component took the request (#4253).
func (e *RequestFault) answerLost() bool { return e.Status >= 200 && e.Status < 300 }

// A 504 is a gateway that heard nothing back: the request may have run.
func (e *RetryableAnswer) answerLost() bool { return e.Status == http.StatusGatewayTimeout }
