package simoutpost

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
)

// enrollment is the token a simulator of srv's outpost is started with.
func enrollment(t *testing.T, secret string, srv *bus.Server) string {
	t.Helper()
	tok, err := busca.EnrollmentToken(secret, srv.CACert())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
