package e2e

import (
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestMain routes this package's tests through the storage harness so the
// shared Postgres container is terminated on normal exit. See storagetest.Main.
// It gives every process the tests start one data folder of this run's own,
// so an outpost's spool folder (#3413) is never one an earlier run left
// batches in, which the outpost would send to this run's server. Under the
// netadmin tag it then fails the run if a test left the simulator's network
// rules behind (#3381).
func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	if os.Getenv("OMNIGLASS_DATA_DIR") == "" {
		dir, err := os.MkdirTemp("", "og-e2e-data-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		os.Setenv("OMNIGLASS_DATA_DIR", dir)
	}
	code := storagetest.Main(m)
	if code == 0 {
		code = checkNamespaceClean()
	}
	return code
}
