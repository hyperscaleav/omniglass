package storage

import (
	"slices"
	"testing"
)

// AddApprovalSourceForTest adds a source of another kind to the inbox for
// the rest of the test, as a later kind is added: nothing else changes.
func AddApprovalSourceForTest(t *testing.T, src ApprovalSource) {
	approvalSourcesMu.Lock()
	approvalSources = append(approvalSources, src)
	approvalSourcesMu.Unlock()
	t.Cleanup(func() {
		approvalSourcesMu.Lock()
		defer approvalSourcesMu.Unlock()
		approvalSources = slices.DeleteFunc(approvalSources, func(s ApprovalSource) bool { return s == src })
	})
}

// MatchCountedMost is how many candidates a lookup counts before it stops: a
// record that fits more says one more than this.
const MatchCountedMost = matchCountedMost

// ApprovalsMost is how many items the list holds, the newest.
const ApprovalsMost = approvalsMost

// ErrFillSlotBusy is a write that found the slot it fills changed under it.
var ErrFillSlotBusy = errFillSlotBusy
