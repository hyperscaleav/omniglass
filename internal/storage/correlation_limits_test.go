package storage_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The docs name the limits of a person's own correlation rules (#4197). Each is the one
// the server holds to.
func TestTheDocsNameTheLimitsOfCorrelationRules(t *testing.T) {
	t.Parallel()
	const docs = "../../docs/src/content/docs/"
	if days := storage.ExportPreviewClosedFor / (24 * time.Hour); days != 7 {
		t.Errorf("a preview reads the alarms that cleared in the last %d days: say so in rules.mdx, which says seven, and here", days)
	}
	for page, says := range map[string][]string{
		"admin-guide/automation/rules.mdx": {
			fmt.Sprintf("At most %d rules of your own can be on at once", storage.MaxOwnCorrelationRules),
			fmt.Sprintf("Your own rules can put at most %d alarms under one root", storage.MaxCorrelationGroup),
			fmt.Sprintf("When more than %d are kept", storage.ExportMaxPastCorrelationRules),
			"cleared in the last seven days",
		},
		"concepts/health-and-alarms/alarms-actions.mdx": {
			fmt.Sprintf("rules put at most %d alarms under one root", storage.MaxCorrelationGroup),
		},
	} {
		raw, err := os.ReadFile(docs + page)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(raw)), " ")
		for _, want := range says {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", page, want)
			}
		}
	}
}
