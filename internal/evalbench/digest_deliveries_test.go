package evalbench

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Whether an alarm is told a second time, when it is promoted after its root
// clears, depends on when the evaluator's ticks fell, so telling one alarm
// twice leaves the same digest. An alarm or a target never told still
// differs, even where a second telling of another makes up the row count.
func TestDigestCountsTheAlarmsToldNotTheTimesTheyWereTold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	prod := storagetest.MintProduct(t, ctx, gw, "projector").Name
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-1", ProductName: &prod}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	var alarms [2]string
	for i, key := range []string{"lamp", "fan"} {
		a, err := gw.RaiseAlarm(ctx, "", "proj-1", storage.AlarmSpec{Severity: "high", Message: key, DedupKey: key})
		if err != nil {
			t.Fatal(err)
		}
		alarms[i] = a.ID
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	type row struct {
		alarm  int
		target string
	}
	// digest is the digest with these raises told, one row each.
	digest := func(rows ...row) string {
		t.Helper()
		if _, err := conn.Exec(ctx, `delete from notification`); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if _, err := conn.Exec(ctx, `insert into notification (alarm_id, component_id, transition, rule_name, type_name, target_name, status)
				select a.id, a.component_id, 'raised', 'page-everyone', 'alarm', $2, 'sent' from alarm a where a.id = $1::uuid`, alarms[r.alarm], r.target); err != nil {
				t.Fatal(err)
			}
		}
		d, err := readDigest(ctx, conn)
		if err != nil {
			t.Fatal(err)
		}
		return d.SHA256
	}
	want := digest(row{0, "ops"}, row{1, "ops"})
	if got := digest(row{0, "ops"}, row{0, "ops"}, row{1, "ops"}); got != want {
		t.Errorf("one alarm told twice hashed %s, want %s: the same alarms were told", got, want)
	}
	if digest(row{0, "ops"}) == want {
		t.Error("an alarm never told hashed the same as one that was")
	}
	if digest(row{0, "ops"}, row{0, "ops"}) == want {
		t.Error("an alarm never told, beside another told twice, hashed the same as both told")
	}
	both := digest(row{0, "ops"}, row{0, "desk"}, row{1, "ops"}, row{1, "desk"})
	if digest(row{0, "ops"}, row{0, "desk"}, row{1, "ops"}) == both {
		t.Error("a target never told of an alarm hashed the same as one that was")
	}
}
