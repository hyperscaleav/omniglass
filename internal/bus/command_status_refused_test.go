package bus

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// reportStore records each report it is asked to store and fails the ones
// whose text carries the unstorable marker.
type reportStore struct {
	fakeStore
	calls []string // the exec error of each call
	// unanswered is which of the calls left the outcome to observation.
	unanswered []bool
	fail       func(execErr, reply string) error
}

func (s *reportStore) RecordCommandExecution(_ context.Context, _ string, _ int64, execErr, reply string) error {
	s.calls, s.unanswered = append(s.calls, execErr), append(s.unanswered, false)
	return s.fail(execErr, reply)
}

func (s *reportStore) RecordUnansweredExecution(_ context.Context, _ string, _ int64, execErr, reply string) error {
	s.calls, s.unanswered = append(s.calls, execErr), append(s.unanswered, true)
	return s.fail(execErr, reply)
}

// A report the store refuses as data (a reply Postgres will not hold) never
// succeeds on a resend: the outpost is told not to send it again, and the
// failure is recorded on the command (#3303).
func TestAnUnstorableCommandReportIsRecordedFailedAndNotResent(t *testing.T) {
	data := &pgconn.PgError{Code: "22P05", Message: "unstorable"}
	s := &reportStore{fail: func(execErr, reply string) error {
		if reply != "" {
			return data
		}
		return nil
	}}
	s2 := &Server{store: s}
	word := s2.recordCommandStatus(context.Background(), "edge-1", []byte(`{"id":7,"reply":"\u0000bad"}`))
	if word != collection.AckOK {
		t.Fatalf("answer %q, want %q: the failure is recorded, nothing is left to resend", word, collection.AckOK)
	}
	if len(s.calls) != 2 || s.calls[1] == "" {
		t.Fatalf("store calls %q, want the report then a recording of its failure", s.calls)
	}
	if !s.unanswered[1] {
		t.Fatal("a clean run whose report could not be stored was recorded as a failed run")
	}
}

// A lost answer reaches the store as one (#4253), and a run that failed does
// not, even when its report could not be stored.
func TestACommandReportSaysWhetherItsAnswerWasLost(t *testing.T) {
	data := &pgconn.PgError{Code: "22P05", Message: "unstorable"}
	for name, tc := range map[string]struct {
		report string
		fail   bool
		want   []bool
	}{
		"failed run":              {`{"id":7,"error":"refused","unanswered":false}`, false, []bool{false}},
		"lost answer":             {`{"id":7,"error":"timeout","unanswered":true}`, false, []bool{true}},
		"failed run, unstorable":  {`{"id":7,"error":"refused","reply":"x","unanswered":false}`, true, []bool{false, false}},
		"lost answer, unstorable": {`{"id":7,"error":"timeout","unanswered":true}`, true, []bool{true, true}},
		// An outpost from before the field cannot say, so the reading decides.
		"older outpost, an error":  {`{"id":7,"error":"timeout"}`, false, []bool{true}},
		"older outpost, a success": {`{"id":7}`, false, []bool{false}},
	} {
		t.Run(name, func(t *testing.T) {
			first := true
			s := &reportStore{fail: func(string, string) error {
				if tc.fail && first {
					first = false
					return data
				}
				return nil
			}}
			(&Server{store: s}).recordCommandStatus(context.Background(), "edge-1", []byte(tc.report))
			if !slices.Equal(s.unanswered, tc.want) {
				t.Fatalf("unanswered = %v, want %v", s.unanswered, tc.want)
			}
		})
	}
}

// When even the failure cannot be recorded the report is refused, never
// answered retry.
func TestAnUnrecordableCommandReportIsRefused(t *testing.T) {
	data := &pgconn.PgError{Code: "22P05", Message: "unstorable"}
	s := &Server{store: &reportStore{fail: func(string, string) error { return data }}}
	if word := s.recordCommandStatus(context.Background(), "edge-1", []byte(`{"id":7}`)); word != collection.AckRefused {
		t.Fatalf("answer %q, want %q", word, collection.AckRefused)
	}
}

// A store failure that is not the report's fault is still a retry.
func TestACommandReportThatFailedForTheStoreIsRetried(t *testing.T) {
	s := &Server{store: &reportStore{fail: func(string, string) error { return errors.New("storage: begin: broken") }}}
	if word := s.recordCommandStatus(context.Background(), "edge-1", []byte(`{"id":7}`)); word != collection.AckRetry {
		t.Fatalf("answer %q, want %q", word, collection.AckRetry)
	}
}
