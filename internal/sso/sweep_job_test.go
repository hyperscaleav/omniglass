package sso

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// noProviderStore names no provider: the sweep has nothing to re-check.
type noProviderStore struct{ asked int }

func (n *noProviderStore) SSOProvider(context.Context, string) (*storage.SSOProvider, error) {
	n.asked++
	return nil, nil
}
func (*noProviderStore) EgressPolicy(context.Context) (egress.Policy, error) {
	return egress.Policy{}, nil
}
func (*noProviderStore) LinksToRecheck(context.Context, string) ([]storage.LinkRecheck, error) {
	return nil, nil
}
func (*noProviderStore) ClaimLinkRecheck(context.Context, string, time.Duration) (storage.LinkRecheck, bool, error) {
	return storage.LinkRecheck{}, false, nil
}
func (*noProviderStore) ReleaseLinkRecheck(context.Context, string, time.Time) error { return nil }
func (*noProviderStore) AcceptLinkRefresh(context.Context, string, time.Time, string, time.Duration, *storage.IdPGroups) error {
	return nil
}
func (*noProviderStore) RevokeLink(context.Context, string, time.Time, string) (int, error) {
	return 0, nil
}

// The re-check is a job on the clock (#3268): one server's pass at a time, the
// wait to the next the provider's recheck interval (a minute with none).
func TestSweepIsAClockJob(t *testing.T) {
	st := &noProviderStore{}
	j := NewSweeper(st, egress.Options{}, nil).Job()
	if j.Name != "sso-recheck" || j.Every <= 0 {
		t.Fatalf("job = %q every %v, want sso-recheck on an interval", j.Name, j.Every)
	}
	if got := j.Run(context.Background(), clock.Fire{Token: 1}); got != idleEvery {
		t.Errorf("a run with no provider waits %v, want %v", got, idleEvery)
	}
	if st.asked != 1 {
		t.Errorf("a run read the provider %d times, want once", st.asked)
	}
}
