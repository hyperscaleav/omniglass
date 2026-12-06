package clock_test

import (
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestMain reclaims the shared Postgres container the lease tests run against.
func TestMain(m *testing.M) {
	os.Exit(storagetest.Main(m))
}
