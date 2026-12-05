package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// An operator write Postgres aborts as a deadlock is run again whole, up to
// the sample write's bound; any other error, or success, returns at once.
func TestRetryDeadlock(t *testing.T) {
	t.Parallel()
	deadlock := fmt.Errorf("storage: mark: %w", &pgconn.PgError{Code: "40P01"})
	for name, tc := range map[string]struct {
		errs      []error
		wantCalls int
		wantErr   bool
	}{
		"succeeds at once":              {[]error{nil}, 1, false},
		"one deadlock, then it lands":   {[]error{deadlock, nil}, 2, false},
		"another error is not retried":  {[]error{errors.New("refused"), nil}, 1, true},
		"deadlocks past the bound fail": {[]error{deadlock, deadlock, deadlock, deadlock, nil}, sampleWriteAttempts, true},
	} {
		calls := 0
		got, err := retryDeadlock(context.Background(), func() (int, error) {
			calls++
			return calls, tc.errs[calls-1]
		})
		if calls != tc.wantCalls || (err != nil) != tc.wantErr || got != calls {
			t.Errorf("%s: %d calls (err %v, value %d), want %d calls, error %v", name, calls, err, got, tc.wantCalls, tc.wantErr)
		}
	}
}
