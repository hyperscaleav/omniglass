package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The classifier that decides whether a failed landing counts toward a batch's
// abandon bound (#3300): a database that is away must never.
func TestDatabaseUnavailable(t *testing.T) {
	t.Parallel()
	pg := func(code string) error { return &pgconn.PgError{Code: code} }
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"deadline on the landing", fmt.Errorf("land: %w", context.DeadlineExceeded), false},
		{"connect that ran into the deadline", fmt.Errorf("acquire: %w", errors.Join(&pgconn.ConnectError{}, context.DeadlineExceeded)), true},
		{"canceled", context.Canceled, true},
		{"connection refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, true},
		{"eof", io.ErrUnexpectedEOF, true},
		{"closed pool", errors.New("closed pool"), true},
		{"connect error", fmt.Errorf("acquire: %w", &pgconn.ConnectError{}), true},
		{"admin shutdown", pg("57P01"), true},
		{"crash shutdown", pg("57P02"), true},
		{"cannot connect now", pg("57P03"), true},
		{"connection exception", pg("08006"), true},
		{"read only transaction", pg("25006"), true},
		{"too many connections", pg("53300"), true},
		{"disk full", pg("53100"), true},
		{"out of memory", pg("53200"), true},
		{"insufficient resources", pg("53000"), true},
		{"invalid authorization", pg("28000"), true},
		{"invalid password", pg("28P01"), true},
		{"database does not exist", pg("3D000"), true},
		{"wrapped", fmt.Errorf("a: %w", fmt.Errorf("b: %w", pg("57P01"))), true},
		{"unique violation", pg("23505"), false},
		{"data error", pg("22P05"), false},
		{"check violation", pg("23514"), false},
		{"plain error", errors.New("the catalog read failed on a row"), false},
	} {
		if got := DatabaseUnavailable(c.err); got != c.want {
			t.Errorf("%s: DatabaseUnavailable(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}
