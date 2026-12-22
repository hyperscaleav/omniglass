package cli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/clock"
)

type fakeSweeper struct {
	n     int
	err   error
	calls int
}

func (f *fakeSweeper) SweepAbandonedAdds(context.Context) (int, error) {
	f.calls++
	return f.n, f.err
}

// TestAbandonedAddSweepJob: the job sweeps once per fire, waits its own
// interval, and says in the log what it removed and what it could not.
func TestAbandonedAddSweepJob(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	f := &fakeSweeper{n: 2, err: errors.New("a child was put under it")}
	j := abandonedAddSweepJob(f, log)
	if j.Name != abandonedAddJob || j.Every != abandonedAddEvery {
		t.Errorf("job = %s every %s, want %s every %s", j.Name, j.Every, abandonedAddJob, abandonedAddEvery)
	}
	if wait := j.Run(context.Background(), clock.Fire{}); wait != 0 {
		t.Errorf("wait = %s, want 0 (the job's own interval)", wait)
	}
	if f.calls != 1 {
		t.Errorf("sweeps = %d, want 1", f.calls)
	}
	out := buf.String()
	if !strings.Contains(out, "components=2") || !strings.Contains(out, "a child was put under it") {
		t.Errorf("log = %q, want the count and the error", out)
	}
}
