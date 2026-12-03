package storage

import (
	"os"
	"strings"
	"testing"
)

// The console tells a consequence's held-back notification from a snoozed
// one by the reason's prefix (web/src/components/NotificationStatusPill.tsx,
// isConsequenceReason): the server's wording and the console's match must
// move together (#3100).
func TestTheConsoleReadsTheConsequenceReasonsPrefix(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../web/src/components/NotificationStatusPill.tsx")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "a consequence of an upstream outage"
	if !strings.HasPrefix(ConsequenceSuppressed, prefix) {
		t.Fatalf("ConsequenceSuppressed = %q, want it to start %q", ConsequenceSuppressed, prefix)
	}
	if !strings.Contains(string(src), `startsWith("`+prefix+`")`) {
		t.Errorf("the console's pill no longer matches %q; it would read a consequence's row as snoozed", prefix)
	}
}
