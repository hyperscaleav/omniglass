package evalbench

import (
	"slices"
	"testing"
)

// The records fleet picks the first share of the components with a collected
// key, by id, each once, whatever order their series come in.
func TestTheRecordsFleetPicksTheSameComponentsEachTime(t *testing.T) {
	series := []Series{{Owner: "c", Writer: WriterPush}, {Owner: "a", Writer: WriterPush}, {Owner: "a", Writer: WriterPush},
		{Owner: "b", Writer: WriterProbe}, {Owner: "d", Writer: WriterPush}}
	for share, want := range map[float64][]string{0: {}, 0.5: {"a", "c"}, 0.8: {"a", "c", "d"}, 1: {"a", "c", "d"}, 2: {"a", "c", "d"}} {
		if got := pickRecordOwners(series, share); !slices.Equal(got, want) {
			t.Errorf("share %v: %v, want %v", share, got, want)
		}
	}
}
