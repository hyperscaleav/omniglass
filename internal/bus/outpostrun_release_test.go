package bus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// outpostOn is a store whose outpost last named release.
type outpostOn struct {
	fakeStore
	release string
}

func (s outpostOn) GetOutpost(context.Context, string, scope.Set) (*storage.Outpost, error) {
	now := time.Now()
	return &storage.Outpost{LastHeartbeatAt: &now, ReleaseVersion: &s.release}, nil
}

// An on-demand run is never sent to an outpost on another release (#3403): an
// older outpost cannot be trusted to refuse it. The server has no connection
// here, so sending would panic.
func TestARunIsNotSentToAnOutpostOnAnotherRelease(t *testing.T) {
	s := &Server{store: outpostOn{release: "v0.1.0"}, release: "v0.2.0"}
	_, err := s.runOnOutpost(context.Background(), "edge-1", collection.RunRequest{}, time.Second)
	if !errors.Is(err, collection.ErrOutpostRelease) || !strings.Contains(err.Error(), "upgrade the outpost to v0.2.0") {
		t.Fatalf("run = %v, want ErrOutpostRelease saying what to upgrade to", err)
	}
}
