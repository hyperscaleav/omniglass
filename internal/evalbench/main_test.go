package evalbench

import (
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestMain reclaims the Postgres the digest's database test shares.
func TestMain(m *testing.M) {
	os.Exit(storagetest.Main(m))
}
