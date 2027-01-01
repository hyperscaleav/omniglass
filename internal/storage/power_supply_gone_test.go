package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A command deleted with its component while a pull holds it costs the pull
// nothing: the others still go out.
func TestAPowerCycleDeletedMidPullFailsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := gw.ExportRecheckGone(ctx, 4040); err != nil {
		t.Errorf("recheck of a deleted command: %v", err)
	}
}
