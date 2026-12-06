package bus

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// reportStore records each report it is asked to store and fails the ones
// whose text carries the unstorable marker.
type reportStore struct {
	fakeStore
	calls []string // the exec error of each call
	fail  func(execErr, reply string) error
}

func (s *reportStore) RecordCommandExecution(_ context.Context, _ string, _ int64, execErr, reply string) error {
	s.calls = append(s.calls, execErr)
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
