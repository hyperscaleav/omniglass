package api

import (
	"bytes"
	"os"
	"testing"
)

// The console's copy of the shared lists is generated: the committed file is what
// make gen writes.
func TestSharedListsTSIsCurrent(t *testing.T) {
	t.Parallel()
	committed, err := os.ReadFile("../../web/src/lib/shared_lists.gen.ts")
	if err != nil {
		t.Fatalf("read committed shared_lists.gen.ts (run make gen and commit it): %v", err)
	}
	if !bytes.Equal(committed, SharedListsTS()) {
		t.Error("web/src/lib/shared_lists.gen.ts drifted from the server's shared lists: run make gen and commit the result")
	}
}

func TestWholeInstallWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tokens []string
		want   bool
	}{
		{[]string{"vendor", "update"}, true},
		{[]string{"rule", "create"}, true},
		{[]string{"tag", "delete"}, true},
		{[]string{"platform", "update"}, true},
		{[]string{"vendor", "read"}, false},
		{[]string{"driver", "preview"}, false},
		{[]string{"platform", "read"}, false},
		{[]string{"component", "update"}, false},
		{[]string{"vendor"}, false},
	} {
		if got := wholeInstallWrite(tc.tokens...); got != tc.want {
			t.Errorf("wholeInstallWrite(%v) = %v, want %v", tc.tokens, got, tc.want)
		}
	}
}
