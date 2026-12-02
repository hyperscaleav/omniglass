package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The decision a server makes at boot about the database it was handed, by
// whether it runs as a lab and what the database holds.
func TestCheckLabMark(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                     string
		labMode, marked, holding bool
		want                     error
	}{
		{"a real server on a real database", false, false, true, nil},
		{"a real server on an empty database", false, false, false, nil},
		{"a real server on a lab's database", false, true, true, storage.ErrLabDatabase},
		{"a real server on a marked but empty database", false, true, false, storage.ErrLabDatabase},
		{"a lab on its own database", true, true, true, nil},
		{"a lab on a fresh database", true, false, false, nil},
		{"a lab on a real database", true, false, true, storage.ErrNotLabDatabase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := storage.CheckLabMark(tc.labMode, tc.marked, tc.holding)
			if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
				t.Fatalf("CheckLabMark(lab=%v, marked=%v, holding=%v) = %v, want %v", tc.labMode, tc.marked, tc.holding, err, tc.want)
			}
		})
	}
}

// Each refusal says why and what to do, in words an operator can act on.
func TestLabMarkRefusalsSayWhatToDo(t *testing.T) {
	t.Parallel()
	for _, err := range []error{storage.ErrLabDatabase, storage.ErrNotLabDatabase} {
		msg := err.Error()
		for _, want := range []string{"lab", "database"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%q does not mention %q", msg, want)
			}
		}
	}
}

// The mark round-trips: a fresh database is unmarked and holds no data; the
// lab marks it; marking again keeps the first mark; and an owner makes it hold
// data.
func TestLabMarkRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	st, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Marked || st.HoldsData {
		t.Fatalf("a fresh database: %+v, want unmarked and holding nothing", st)
	}
	if err := gw.MarkLab(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Marked || first.MarkedAt.IsZero() {
		t.Fatalf("after MarkLab: %+v, want marked with a time", first)
	}
	if err := gw.MarkLab(ctx); err != nil {
		t.Fatal(err)
	}
	again, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !again.MarkedAt.Equal(first.MarkedAt) {
		t.Fatalf("a second MarkLab moved the mark from %s to %s", first.MarkedAt, again.MarkedAt)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "owner", SecretHash: []byte("h"), Prefix: "p"}); err != nil {
		t.Fatal(err)
	}
	if st, err := gw.LabState(ctx); err != nil || !st.HoldsData {
		t.Fatalf("with an owner: %+v (%v), want it to hold data", st, err)
	}
}

// A lab remembers the plan it was seeded with (#2938): a mark written before
// the record reads as none, recording marks and keeps the mark's time, and a
// later record replaces the earlier one.
func TestLabPlanRecordRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if got, err := gw.LabPlan(ctx); err != nil || got.Recorded() {
		t.Fatalf("an unmarked database: %+v (%v), want no record", got, err)
	}
	if err := gw.MarkLab(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.LabPlan(ctx); err != nil || got.Recorded() {
		t.Fatalf("a mark without a record: %+v (%v), want no record", got, err)
	}
	first, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := storage.LabPlan{Scenario: "corporate", Systems: 20, Scene: "training", Digest: "abc"}
	if err := gw.RecordLabPlan(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.LabPlan(ctx); err != nil || got != want {
		t.Fatalf("after recording: %+v (%v), want %+v", got, err, want)
	}
	next := storage.LabPlan{Scenario: "corporate", Systems: 30}
	if err := gw.RecordLabPlan(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.LabPlan(ctx); err != nil || got != next {
		t.Fatalf("after recording again: %+v (%v), want %+v with no scene", got, err, next)
	}
	if again, err := gw.LabState(ctx); err != nil || !again.MarkedAt.Equal(first.MarkedAt) {
		t.Fatalf("recording moved the mark from %s to %s (%v)", first.MarkedAt, again.MarkedAt, err)
	}
}

// The lab's seed reads the mark BEFORE it migrates, so it refuses a real
// database without first moving it to the lab's schema: on a schema that
// predates the mark (no lab_mark table), the state reads unmarked, and an
// owner still reads as data.
func TestLabStateReadsASchemaWithoutTheMark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "owner", SecretHash: []byte("h"), Prefix: "p"}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `drop table lab_mark`); err != nil {
		t.Fatal(err)
	}
	st, err := gw.LabState(ctx)
	if err != nil {
		t.Fatalf("a schema without the mark: %v", err)
	}
	if st.Marked || !st.HoldsData {
		t.Fatalf("got %+v, want unmarked and holding data", st)
	}
}
