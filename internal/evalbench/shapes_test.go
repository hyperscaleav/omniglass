package evalbench

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// runStatement runs one statement through the ledger's tracer as the bench's
// event pass would, booking took and the rows its tag names.
func runStatement(l *ledger, ctx context.Context, sql string, rows int) {
	c := l.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql})
	l.TraceQueryEnd(c, nil, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", rows))})
}

func shapesOf(t *testing.T, l *ledger, phase string) []StatementShape {
	t.Helper()
	for _, ph := range pipelinePhases([]*ledger{l}) {
		if ph.Phase == phase {
			return ph.StatementShapes
		}
	}
	t.Fatalf("no phase %s", phase)
	return nil
}

// TestShapesGroupBySQLWithoutWhitespace: the same statement spaced two ways
// is one shape, a different statement another, and each is booked to the
// phase running when it started.
func TestShapesGroupBySQLWithoutWhitespace(t *testing.T) {
	var l ledger
	ctx := l.on(context.Background(), PhaseCalc)
	end := l.PipelinePhase(storage.PipelineEventPass)
	runStatement(&l, ctx, "update  t\n   set a = $1 where id = $2", 3)
	runStatement(&l, ctx, "update t set a = $1\twhere id = $2", 2)
	runStatement(&l, ctx, "select 1", 1)
	runStatement(&l, ctx, "COMMIT", 0)
	end()
	end = l.PipelinePhase(storage.PipelineSystemPass)
	runStatement(&l, ctx, "update t set a = $1 where id = $2", 7)
	end()
	// A statement outside any phase is in no shape.
	runStatement(&l, ctx, "select outside", 1)

	ev := shapesOf(t, &l, storage.PipelineEventPass)
	if len(ev) != 3 {
		t.Fatalf("event pass shapes %+v, want 3", ev)
	}
	var upd *StatementShape
	var commit *StatementShape
	for i := range ev {
		switch {
		case strings.HasPrefix(ev[i].SQL, "update"):
			upd = &ev[i]
		case ev[i].Commit:
			commit = &ev[i]
		}
	}
	if upd == nil || upd.Count != 2 || upd.Rows != 5 || upd.SQL != "update t set a = $1 where id = $2" || len(upd.Hash) == 0 {
		t.Errorf("update shape %+v, want 2 statements, 5 rows, whitespace collapsed", upd)
	}
	if commit == nil || commit.Count != 1 {
		t.Errorf("commit shape %+v, want one commit", commit)
	}
	sys := shapesOf(t, &l, storage.PipelineSystemPass)
	if len(sys) != 1 || sys[0].Count != 1 || sys[0].Rows != 7 {
		t.Fatalf("system pass shapes %+v, want the one update", sys)
	}
	if sys[0].Hash != upd.Hash {
		t.Errorf("the same statement has hash %s in one phase and %s in another", upd.Hash, sys[0].Hash)
	}
	for _, ph := range pipelinePhases([]*ledger{&l}) {
		var n int64
		var ms float64
		for _, s := range ph.StatementShapes {
			n += s.Count
			ms += s.TotalMs
		}
		if n != ph.Statements || ms > ph.DBMs+0.01*float64(len(ph.StatementShapes)) || ms < ph.DBMs-0.01*float64(len(ph.StatementShapes)) {
			t.Errorf("phase %s: shapes %d statements %.2f ms, phase %d statements %.2f ms", ph.Phase, n, ms, ph.Statements, ph.DBMs)
		}
	}
}

// TestShapesKeepTheTenCostliest: of twelve shapes the report keeps the ten
// with the most time, costliest first, and the full text of each is in the
// run's map by its hash.
func TestShapesKeepTheTenCostliest(t *testing.T) {
	var l ledger
	end := l.PipelinePhase(storage.PipelineCalcDrain)
	pi := pipeIndex(storage.PipelineCalcDrain)
	for i := range 12 {
		sh := l.shapeOf(fmt.Sprintf("select %d from t", i))
		for range i + 1 {
			l.bookShape(pi, sh, time.Duration(i+1)*time.Millisecond, 1)
		}
	}
	end()
	phases := pipelinePhases([]*ledger{&l})
	got := phases[0].StatementShapes
	if len(got) != 10 {
		t.Fatalf("%d shapes, want 10", len(got))
	}
	for i, s := range got {
		want := 11 - i
		if s.Count != int64(want+1) || s.SQL != fmt.Sprintf("select %d from t", want) {
			t.Errorf("shape %d is %+v, want select %d", i, s, want)
		}
	}
	if r := phases[0].ShapesRest; r == nil || r.Shapes != 2 || r.Count != 3 || r.TotalMs != 5 {
		t.Errorf("rest %+v, want the two cut shapes: 3 statements in 5 ms", r)
	}
	if got[0].MaxMs != 12 || got[0].TotalMs != 144 || got[0].MeanMs != 12 {
		t.Errorf("costliest %+v, want max 12, total 144, mean 12 ms", got[0])
	}
	texts := statementTexts([]*ledger{&l}, phases)
	if len(texts) != 10 || texts[got[0].Hash] != "select 11 from t" {
		t.Errorf("texts %v, want the ten reported shapes' full text", texts)
	}
}

// TestShapeHeadIsShort: a long statement is cut for the report, its hash and
// its text in the run's map are of the whole.
func TestShapeHeadIsShort(t *testing.T) {
	var l ledger
	long := "select " + strings.Repeat("a, ", 200) + "z from t"
	end := l.PipelinePhase(storage.PipelineEventPass)
	runStatement(&l, l.on(context.Background(), PhaseCalc), long, 1)
	end()
	phases := pipelinePhases([]*ledger{&l})
	s := phases[0].StatementShapes[0]
	if len(s.SQL) > 170 || !strings.HasPrefix(long, strings.TrimSuffix(s.SQL, "...")) {
		t.Errorf("head %q (%d bytes), want about 160", s.SQL, len(s.SQL))
	}
	if statementTexts([]*ledger{&l}, phases)[s.Hash] != strings.Join(strings.Fields(long), " ") {
		t.Errorf("the map does not hold the whole text")
	}
}

// TestShapesLeaveTheWarmupOut: what ran before the baseline is not in the
// window's shapes.
func TestShapesLeaveTheWarmupOut(t *testing.T) {
	var l ledger
	ctx := l.on(context.Background(), PhaseCalc)
	end := l.PipelinePhase(storage.PipelineEventPass)
	runStatement(&l, ctx, "select warm", 1)
	end()
	base := l.baseline()
	end = l.PipelinePhase(storage.PipelineEventPass)
	runStatement(&l, ctx, "select warm", 1)
	runStatement(&l, ctx, "select steady", 1)
	end()
	l.subtract(base)
	got := shapesOf(t, &l, storage.PipelineEventPass)
	var warm, steady int64
	for _, s := range got {
		switch s.SQL {
		case "select warm":
			warm = s.Count
		case "select steady":
			steady = s.Count
		}
	}
	if warm != 1 || steady != 1 {
		t.Errorf("shapes %+v, want one of each in the window", got)
	}
}

// TestTracerCostStaysSmall guards the hot path: a statement booked to a shape
// costs well under a microsecond.
func TestTracerCostStaysSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	var l ledger
	end := l.PipelinePhase(storage.PipelineEventPass)
	defer end()
	ctx := l.on(context.Background(), PhaseCalc)
	sql := "update t set a = $1 where id = $2 and b in (select b from u where c = $3)"
	const n = 200000
	start := time.Now()
	for range n {
		l.TraceQueryEnd(l.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql}), nil, pgx.TraceQueryEndData{})
	}
	per := time.Since(start) / n
	t.Logf("%v a statement with shapes", per)
	if per > 2*time.Microsecond {
		t.Errorf("%v a statement, want under 2 us", per)
	}
}
