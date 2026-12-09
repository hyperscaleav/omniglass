package e2e

import (
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestMain routes this package's tests through the storage harness so the
// shared Postgres container is terminated on normal exit. See storagetest.Main.
// Under the netadmin tag it then fails the run if a test left the simulator's
// network rules behind (#3381).
func TestMain(m *testing.M) {
	code := storagetest.Main(m)
	if code == 0 {
		code = checkNamespaceClean()
	}
	os.Exit(code)
}
