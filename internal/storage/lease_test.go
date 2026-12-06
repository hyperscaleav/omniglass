package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

func leaseGW(t *testing.T) (*storage.PG, *pgx.Conn) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return gw, conn
}

func TestLeaseTakenOnceUntilExpiry(t *testing.T) {
	t.Parallel()
	gw, _ := leaseGW(t)
	ctx := context.Background()
	e1, _, _, ok, err := gw.TakeLease(ctx, "job", "a", 400*time.Millisecond, time.Minute)
	if err != nil || !ok || e1 != 1 {
		t.Fatalf("first take: epoch %d ok %v err %v", e1, ok, err)
	}
	if _, _, _, ok, _ := gw.TakeLease(ctx, "job", "b", 400*time.Millisecond, time.Minute); ok {
		t.Fatal("b took a lease a holds")
	}
	if ok, err := gw.RenewLease(ctx, "job", "b", e1, time.Second, nil); err != nil || ok {
		t.Fatalf("a non-holder renewed: ok %v err %v", ok, err)
	}
	if ok, err := gw.RenewLease(ctx, "job", "a", e1+1, time.Second, nil); err != nil || ok {
		t.Fatalf("a stale epoch renewed: ok %v err %v", ok, err)
	}
	if ok, err := gw.RenewLease(ctx, "job", "a", e1, 400*time.Millisecond, nil); err != nil || !ok {
		t.Fatalf("holder renew: ok %v err %v", ok, err)
	}
	time.Sleep(500 * time.Millisecond)
	e2, _, _, ok, err := gw.TakeLease(ctx, "job", "b", time.Second, time.Minute)
	if err != nil || !ok || e2 != e1+1 {
		t.Fatalf("takeover after expiry: epoch %d (want %d) ok %v err %v", e2, e1+1, ok, err)
	}
	if ok, _ := gw.RenewLease(ctx, "job", "a", e1, time.Second, nil); ok {
		t.Fatal("the frozen holder renewed under its old epoch after takeover")
	}
}

func TestLeaseReleaseKeepsEpochAndSchedule(t *testing.T) {
	t.Parallel()
	gw, _ := leaseGW(t)
	ctx := context.Background()
	e, _, _, _, _ := gw.TakeLease(ctx, "job", "a", time.Minute, time.Hour)
	wait := 10 * time.Minute
	if ok, err := gw.RenewLease(ctx, "job", "a", e, time.Minute, &wait); err != nil || !ok {
		t.Fatalf("finish: ok %v err %v", ok, err)
	}
	if err := gw.ReleaseLease(ctx, "job", "a", e); err != nil {
		t.Fatal(err)
	}
	l, ok, err := gw.ReadLease(ctx, "job")
	if err != nil || !ok || l.Holder != "" || l.Epoch != e {
		t.Fatalf("released lease: %+v ok %v err %v", l, ok, err)
	}
	e2, ran, nextIn, ok, _ := gw.TakeLease(ctx, "job", "b", time.Minute, time.Hour)
	if !ok || e2 != e+1 {
		t.Fatalf("take after release: epoch %d ok %v", e2, ok)
	}
	if ran.IsZero() || nextIn < 9*time.Minute || nextIn > 10*time.Minute {
		t.Fatalf("schedule not kept: ran %v nextIn %v", ran, nextIn)
	}
}

func TestLeaseTakeClampsASkewedSchedule(t *testing.T) {
	t.Parallel()
	gw, conn := leaseGW(t)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `insert into public.lease (name, holder, epoch, expires_at, ran_at, next_at)
		values ('job', '', 5, now(), now() + interval '1 day', now() + interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	e, ran, nextIn, ok, err := gw.TakeLease(ctx, "job", "a", time.Minute, time.Minute)
	if err != nil || !ok || e != 6 {
		t.Fatalf("take: epoch %d ok %v err %v", e, ok, err)
	}
	if ran.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("previous run left in the future: %v", ran)
	}
	if nextIn > time.Minute {
		t.Fatalf("next due %v ahead; want clamped to one interval", nextIn)
	}
}
