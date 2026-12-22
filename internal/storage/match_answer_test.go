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
			answers: []matchAnswer{{target: "c2", proven: true}, {target: "c1", ownTorn: true, proven: true}},
			want:    []matchCandidate{{id: "c1", torn: true}, {id: "c2"}},
		},
		{
			name:    "a value another link sent stands on that link",
			answers: []matchAnswer{{target: "c1", rel: "r9", through: []string{"r9"}, proven: true}, {target: "c1", rel: "r3", through: []string{"r3", "r1"}, proven: true}},
			want:    []matchCandidate{{id: "c1", proof: "r3"}},
		},
		{
			name:    "the candidate's own value counts before a link's",
			answers: []matchAnswer{{target: "c1", rel: "r3", through: []string{"r3"}}, {target: "c1", proven: true}},
			want:    []matchCandidate{{id: "c1"}},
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
			answers: []matchAnswer{{target: "c1", rel: "r3", through: []string{"r3"}, tornBy: []string{"r5"}, proven: true}, {target: "c2", rel: "r4", through: []string{"r4"}, tornBy: []string{"r5", "r6"}, proven: true}},
			want:    []matchCandidate{{id: "c1", proof: "r3"}, {id: "c2", proof: "r4", torn: true}},
		},
		{
			name:    "a candidate says two values only when every answer for it does",
			answers: []matchAnswer{{target: "c1", ownTorn: true, proven: true}, {target: "c1", rel: "r3", through: []string{"r3"}}},
			want:    []matchCandidate{{id: "c1"}},
		},
		{
			name:    "a candidate a person took the record off",
			answers: []matchAnswer{{target: "c1", proven: true}, {target: "c2", proven: true}},
			ended:   map[string]bool{"c2": true},
			want:    []matchCandidate{{id: "c1"}, {id: "c2", ended: true}},
		},
		// Whose word the value is (#3889).
		{
			name:    "a typed value is its typist's word, a pushed one nobody's",
			answers: []matchAnswer{{target: "c1", typist: "u1"}, {target: "c2"}},
			want:    []matchCandidate{{id: "c1", words: [][]string{{"u1"}}}, {id: "c2", words: [][]string{nil}}},
		},
		{
			name:    "a typed value beside one an outpost read is proven",
			answers: []matchAnswer{{target: "c1", typist: "u1"}, {target: "c1", proven: true}},
			want:    []matchCandidate{{id: "c1"}},
		},
		{
			name:    "a system found on two components' typed values is either typist's word",
			answers: []matchAnswer{{target: "s1", typist: "u1"}, {target: "s1", typist: "u2"}, {target: "s1", typist: "u1"}},
			want:    []matchCandidate{{id: "s1", words: [][]string{{"u1", "u2"}}}},
		},
		{
			name:    "a link that proves it comes before one that does not",
			answers: []matchAnswer{{target: "c1", rel: "r1", through: []string{"r1"}}, {target: "c1", rel: "r3", through: []string{"r3"}, proven: true}},
			want:    []matchCandidate{{id: "c1", proof: "r3"}},
		},
		{
			name:    "a value through a link that is not trusted is nobody's word",
			answers: []matchAnswer{{target: "c1", rel: "r1", through: []string{"r1"}}},
			want:    []matchCandidate{{id: "c1", proof: "r1", words: [][]string{nil}}},
		},
	}
	for _, c := range cases {
		if got := answerRecord(c.link, c.answers, c.ended); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}
