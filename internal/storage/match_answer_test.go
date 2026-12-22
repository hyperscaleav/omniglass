package storage

import (
	"reflect"
	"testing"
)

// A record takes its question's answers by its own link (#3760): what one
// value is found on is asked once for every record that says it, and each
// record then keeps what holds for it.
func TestARecordTakesItsQuestionsAnswers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		link    string
		answers []matchAnswer
		ended   map[string]bool
		want    []matchCandidate
	}{
		{name: "nothing found", want: nil},
		{
			name:    "a candidate that says the value itself, in order",
			answers: []matchAnswer{{target: "c2"}, {target: "c1", ownTorn: true}},
			want:    []matchCandidate{{id: "c1", torn: true, sure: true}, {id: "c2", sure: true}},
		},
		{
			name:    "a value another link sent stands on that link",
			answers: []matchAnswer{{target: "c1", rel: "r9", through: []string{"r9"}}, {target: "c1", rel: "r3", through: []string{"r3", "r1"}}},
			want:    []matchCandidate{{id: "c1", proof: "r3"}},
		},
		{
			name:    "the candidate's own value counts before a link's",
			answers: []matchAnswer{{target: "c1", rel: "r3", through: []string{"r3"}}, {target: "c1"}},
			want:    []matchCandidate{{id: "c1", sure: true}},
		},
		{
			name:    "a link that is not sound proof is no answer",
			answers: []matchAnswer{{target: "c1", rel: "r3"}},
			want:    nil,
		},
		{
			name:    "a link that stands on the record's own link is no answer",
			link:    "r1",
			answers: []matchAnswer{{target: "c1", rel: "r3", through: []string{"r3", "r1"}}},
			want:    nil,
		},
		{
			name:    "another link's other value counts, the record's own does not",
			link:    "r5",
			answers: []matchAnswer{{target: "c1", rel: "r3", through: []string{"r3"}, tornBy: []string{"r5"}}, {target: "c2", rel: "r4", through: []string{"r4"}, tornBy: []string{"r5", "r6"}}},
			want:    []matchCandidate{{id: "c1", proof: "r3"}, {id: "c2", proof: "r4", torn: true}},
		},
		{
			name:    "a candidate says two values only when every answer for it does",
			answers: []matchAnswer{{target: "c1", ownTorn: true}, {target: "c1", rel: "r3", through: []string{"r3"}}},
			want:    []matchCandidate{{id: "c1", sure: true}},
		},
		{
			name:    "a candidate a person took the record off",
			answers: []matchAnswer{{target: "c1"}, {target: "c2"}},
			ended:   map[string]bool{"c2": true},
			want:    []matchCandidate{{id: "c1", sure: true}, {id: "c2", ended: true, sure: true}},
		},
		// Whose word the value is (#3889).
		{
			name:    "a value a person typed is sure of nothing, and says who typed it",
			answers: []matchAnswer{{target: "c1", typed: true, typist: "u1"}, {target: "c2", typed: true}},
			want:    []matchCandidate{{id: "c1", typists: []string{"u1"}}, {id: "c2"}},
		},
		{
			name:    "a typed value beside the candidate's own report is sure",
			answers: []matchAnswer{{target: "c1", typed: true, typist: "u1"}, {target: "c1"}},
			want:    []matchCandidate{{id: "c1", sure: true, typists: []string{"u1"}}},
		},
		{
			name:    "a trusted link is the proof before one that is not, and is sure",
			answers: []matchAnswer{{target: "c1", rel: "r1", through: []string{"r1"}}, {target: "c1", rel: "r3", through: []string{"r3"}, relTrusted: true}},
			want:    []matchCandidate{{id: "c1", proof: "r3", sure: true}},
		},
		{
			name:    "a value through a link that is not trusted is sure of nothing",
			answers: []matchAnswer{{target: "c1", rel: "r1", through: []string{"r1"}}},
			want:    []matchCandidate{{id: "c1", proof: "r1"}},
		},
	}
	for _, c := range cases {
		if got := answerRecord(c.link, c.answers, c.ended); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}
