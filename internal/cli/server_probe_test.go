package cli

import (
	"context"
	"errors"
	"testing"
)

type writeProberFunc func(context.Context) error

func (f writeProberFunc) ProbeWrite(ctx context.Context) error { return f(ctx) }

// TestDatabaseWriteProbeNeedsNoServerComponent (#3268): the liveness gate's
// database probe passes on a writable database whether or not the boot
// ensured a server component, and fails when the database cannot write.
func TestDatabaseWriteProbeNeedsNoServerComponent(t *testing.T) {
	t.Parallel()
	ok := databaseWriteProbe(writeProberFunc(func(context.Context) error { return nil }))
	if ok.Name != "database write" {
		t.Errorf("probe name = %q", ok.Name)
	}
	if err := ok.Check(context.Background()); err != nil {
		t.Fatalf("probe failed on a writable database: %v", err)
	}
	bad := databaseWriteProbe(writeProberFunc(func(context.Context) error { return errors.New("read-only") }))
	if err := bad.Check(context.Background()); err == nil {
		t.Fatal("probe passed on a database that cannot write")
	}
}
