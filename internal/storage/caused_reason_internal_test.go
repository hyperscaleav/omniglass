package storage

import (
	"os"
	"strings"
	"testing"
)

// The console tells a caused alarm's held-back notification from a snoozed
// one by the reason's prefix (web/src/components/NotificationStatusPill.tsx,
// isCausedReason): the server's wording and the console's match must
// move together (#3100).
func TestTheConsoleReadsTheCausedReasonsPrefix(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../web/src/components/NotificationStatusPill.tsx")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "caused by an upstream outage"
	if !strings.HasPrefix(CausedSuppressed, prefix) {
		t.Fatalf("CausedSuppressed = %q, want it to start %q", CausedSuppressed, prefix)
	}
	if !strings.Contains(string(src), `startsWith("`+prefix+`")`) {
		t.Errorf("the console's pill no longer matches %q; it would read a caused alarm's row as snoozed", prefix)
	}
}
