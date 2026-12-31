package bus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// runsStore is a store with one command waiting for a reading, that keeps how
// each report was recorded.
type runsStore struct {
	fakeStore
	recorded *[]string
}

func (runsStore) OpenCommandRuns(context.Context, string) ([]storage.CommandRun, error) {
	return []storage.CommandRun{{ID: 41, SettleMs: 9000}}, nil
}

func (s runsStore) RecordCommandExecution(context.Context, string, int64, string, string) error {
	*s.recorded = append(*s.recorded, "ran")
	return nil
}

func (s runsStore) RecordUnansweredExecution(context.Context, string, int64, string, string) error {
	*s.recorded = append(*s.recorded, "unanswered")
	return nil
}

func (s runsStore) RecordListedExecution(_ context.Context, _ string, _ int64, _, _ string, unanswered bool) error {
	*s.recorded = append(*s.recorded, map[bool]string{false: "listed", true: "listed, unanswered"}[unanswered])
	return nil
}

// TestOnlyAnOutpostThatAsksIsToldWhatItRan (#4335): an outpost that has just
// started asks which commands it ran; one from an older release sends an empty
// pull and is told nothing new.
func TestOnlyAnOutpostThatAsksIsToldWhatItRan(t *testing.T) {
	t.Parallel()
	s := &Server{store: runsStore{}}
	for asked, want := range map[string]int{"": 0, "{}": 0, "not json": 0, `{"started":true}`: 1} {
		var got collection.CommandPullReply
		s.answerCommands(context.Background(), "edge-1", "", []byte(asked), func(b []byte) error { return json.Unmarshal(b, &got) })
		if len(got.Ran) != want {
			t.Errorf("a pull of %q is told %+v, want %d", asked, got.Ran, want)
		}
	}
}

// unreadRunsStore is a runsStore whose read of what an outpost ran fails.
type unreadRunsStore struct{ runsStore }

func (unreadRunsStore) OpenCommandRuns(context.Context, string) ([]storage.CommandRun, error) {
	return nil, errors.New("the database is away")
}

// TestAnUnreadRunListIsSaid (#4335): the server that cannot read what an
// outpost ran says so, and only to an outpost that asked.
func TestAnUnreadRunListIsSaid(t *testing.T) {
	t.Parallel()
	s := &Server{store: unreadRunsStore{}}
	for asked, want := range map[string]bool{"": false, `{"started":true}`: true} {
		var got collection.CommandPullReply
		s.answerCommands(context.Background(), "edge-1", "", []byte(asked), func(b []byte) error { return json.Unmarshal(b, &got) })
		if got.RanUnread != want {
			t.Errorf("a pull of %q: ran_unread %v, want %v", asked, got.RanUnread, want)
		}
	}
}

// TestAReportIsRecordedByWhatItsOutpostSends (#4335): a report that says the
// outpost lists its runs is recorded so; an older outpost's, as it always was.
func TestAReportIsRecordedByWhatItsOutpostSends(t *testing.T) {
	t.Parallel()
	for report, want := range map[string]string{
		`{"id":7,"unanswered":false}`:                                  "ran",
		`{"id":7,"error":"no answer","unanswered":true}`:               "unanswered",
		`{"id":7,"error":"no answer"}`:                                 "unanswered",
		`{"id":7,"unanswered":false,"lists_runs":true}`:                "listed",
		`{"id":7,"error":"lost","unanswered":true,"lists_runs":true}`:  "listed, unanswered",
		`{"id":7,"error":"busy","unanswered":false,"lists_runs":true}`: "listed",
	} {
		var recorded []string
		s := &Server{store: runsStore{recorded: &recorded}}
		if word := s.recordCommandStatus(context.Background(), "edge-1", []byte(report)); word != collection.AckOK {
			t.Errorf("%s: answered %q", report, word)
		}
		if len(recorded) != 1 || recorded[0] != want {
			t.Errorf("%s: recorded %v, want %s", report, recorded, want)
		}
	}
}
