package outpost_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
)

// enrollment is the token an outpost of srv is started with, for the secret a
// test stored the hash of.
func enrollment(t *testing.T, secret string, srv *bus.Server) string {
	t.Helper()
	return enrollmentUnder(t, secret, srv.CACert())
}

func enrollmentUnder(t *testing.T, secret string, caPEM []byte) string {
	t.Helper()
	tok, err := busca.EnrollmentToken(secret, caPEM)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func testCA(t *testing.T) []byte {
	t.Helper()
	ca, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca.CertPEM()
}
