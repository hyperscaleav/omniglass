package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// A release that a lock, or a database going away, kept out is tried again. One
// that failed for any other reason would fail the same way, so it is not (#3820).
func TestReleaseMayPassOnlyWhenARetryCanChangeIt(t *testing.T) {
	t.Parallel()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"a lock wait that timed out", context.Background(), fmt.Errorf("storage: release series: %w", &pgconn.PgError{Code: "55P03"}), true},
		{"a deadlock", context.Background(), &pgconn.PgError{Code: "40P01"}, true},
		{"a server stopping", stopped, errors.New("context canceled"), true},
		{"the database shutting down", context.Background(), &pgconn.PgError{Code: "57P01"}, true},
		{"a broken statement", context.Background(), &pgconn.PgError{Code: "42703"}, false},
		{"any other error", context.Background(), errors.New("boom"), false},
	} {
		if got := releaseMayPass(tc.ctx, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
