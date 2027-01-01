package storage_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The docs say how far back a preview reads (#4197), as the server does.
func TestTheDocsSayHowFarBackAPreviewReads(t *testing.T) {
	t.Parallel()
	if days := storage.ExportPreviewClosedFor / (24 * time.Hour); days != 7 {
		t.Errorf("a preview reads the alarms that cleared in the last %d days: say so in rules.mdx, which says seven, and here", days)
	}
	raw, err := os.ReadFile("../../docs/src/content/docs/admin-guide/automation/rules.mdx")
	if err != nil {
		t.Fatal(err)
	}
	if want := "cleared in the last seven days"; !strings.Contains(strings.Join(strings.Fields(string(raw)), " "), want) {
		t.Errorf("rules.mdx does not say %q", want)
	}
}
