package storage

import (
	"reflect"
	"testing"
	"time"
)

// TestMergeUnmatched folds a tick's groups hearing one unmatched record into
// the one row an upsert can touch (#1582), and leaves distinct records as
// they came, in their order.
func TestMergeUnmatched(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	cases := []struct {
		name string
		in   []UnmatchedRecordWrite
		want []UnmatchedRecordWrite
	}{
		{"nothing", nil, []UnmatchedRecordWrite{}},
		{"distinct records stay apart, in order",
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1), Keys: []string{"k1"}},
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 2, FirstAt: at(2), LastAt: at(3)},
				{ObservedByID: "c2", Key: "serial", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1)},
				{ObservedByID: "c1", Key: "mac", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1)},
			},
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1), Keys: []string{"k1"}},
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 2, FirstAt: at(2), LastAt: at(3)},
				{ObservedByID: "c2", Key: "serial", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1)},
				{ObservedByID: "c1", Key: "mac", Value: "b", Count: 1, FirstAt: at(1), LastAt: at(1)},
			}},
		{"one record folds: counts summed, earliest first, latest last, keys unioned",
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 2, FirstAt: at(5), LastAt: at(6), Keys: []string{"k1", "k2"}},
				{ObservedByID: "c2", Key: "serial", Value: "a", Count: 1, FirstAt: at(0), LastAt: at(0)},
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 3, FirstAt: at(1), LastAt: at(9), Keys: []string{"k2", "k3"}},
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 1, FirstAt: at(4), LastAt: at(4)},
			},
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 6, FirstAt: at(1), LastAt: at(9), Keys: []string{"k1", "k2", "k3"}},
				{ObservedByID: "c2", Key: "serial", Value: "a", Count: 1, FirstAt: at(0), LastAt: at(0)},
			}},
		{"a zero first heard stands for none",
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 1, LastAt: at(2)},
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 1, FirstAt: at(3), LastAt: at(3)},
			},
			[]UnmatchedRecordWrite{
				{ObservedByID: "c1", Key: "serial", Value: "a", Count: 2, FirstAt: at(3), LastAt: at(3)},
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := mergeUnmatched(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mergeUnmatched =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// TestMergeUnmatchedLeavesItsInput holds the merge to its own rows: a caller
// may share the batch's rows, and the fold must not grow their keys.
func TestMergeUnmatchedLeavesItsInput(t *testing.T) {
	t.Parallel()
	in := []UnmatchedRecordWrite{
		{ObservedByID: "c1", Key: "serial", Value: "a", Count: 1, Keys: []string{"k1"}},
		{ObservedByID: "c1", Key: "serial", Value: "a", Count: 1, Keys: []string{"k2"}},
	}
	mergeUnmatched(in)
	if !reflect.DeepEqual(in[0].Keys, []string{"k1"}) || in[0].Count != 1 {
		t.Fatalf("input changed: %+v", in[0])
	}
}
