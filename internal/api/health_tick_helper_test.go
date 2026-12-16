package api_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// tick runs one pass of the evaluation pipeline, as the server's clock does
// every second. A slot reaches its system's health only through the slot
// rules' alarms (#3656), so a test that moves a member runs a tick before it
// reads the system's recorded health.
func tick(t *testing.T, ctx context.Context, gw storage.Gateway) {
	t.Helper()
	if _, err := gw.CalcTick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
}
