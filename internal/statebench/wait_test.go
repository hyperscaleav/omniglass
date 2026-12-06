package statebench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A cluster that never elects a leader fails naming what it waited for, how
// long, and the last answer it got, not a bare "no responders" (#3297).
func TestWaitForNamesWhatItWaitedForAndTheLastCause(t *testing.T) {
	t.Parallel()
	err := waitFor(context.Background(), "stream KV_bench leader", 300*time.Millisecond, func(context.Context) (bool, error) {
		return false, errors.New("stream not found")
	})
	if err == nil {
		t.Fatal("a check that never succeeds returned no error")
	}
	for _, want := range []string{"stream KV_bench leader", "not ready after", "stream not found"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

// A wait whose context ends says so, rather than reporting the cluster as not
// ready.
func TestWaitForReturnsACancelledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := waitFor(ctx, "stream X leader", time.Minute, func(context.Context) (bool, error) { return false, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitFor on a cancelled context returned %v, want context.Canceled", err)
	}
}

// A check that comes good after transient errors succeeds.
func TestWaitForRetriesTransientErrors(t *testing.T) {
	t.Parallel()
	n := 0
	err := waitFor(context.Background(), "stream X leader", 5*time.Second, func(context.Context) (bool, error) {
		n++
		if n < 3 {
			return false, errors.New("no responders")
		}
		return true, nil
	})
	if err != nil || n != 3 {
		t.Fatalf("waitFor: %v after %d checks, want success on the third", err, n)
	}
}
