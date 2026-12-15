package evalbench

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

func TestPoolFiguresAreTheWindowsDifferenceSummedOverReplicas(t *testing.T) {
	from := []storage.PoolStat{
		{Max: 10, AcquireCount: 100, EmptyAcquireCount: 4, EmptyAcquireWait: 40 * time.Millisecond},
		{Max: 10, AcquireCount: 50},
	}
	to := []storage.PoolStat{
		{Max: 10, AcquireCount: 1100, EmptyAcquireCount: 14, EmptyAcquireWait: 140 * time.Millisecond},
		{Max: 10, AcquireCount: 1050, EmptyAcquireCount: 0},
	}
	f := poolFigures(from, to)
	if f.Acquires != 2000 || f.Waited != 10 || f.MaxConns != 20 {
		t.Fatalf("acquires %d waited %d max %d", f.Acquires, f.Waited, f.MaxConns)
	}
	if f.WaitMs != 100 || f.MeanWaitMs != 10 {
		t.Fatalf("wait %v ms, mean %v ms; want 100 and 10", f.WaitMs, f.MeanWaitMs)
	}
}

func TestPoolFiguresWithNoWaitsHaveNoMeanWait(t *testing.T) {
	f := poolFigures([]storage.PoolStat{{}}, []storage.PoolStat{{AcquireCount: 5}})
	if f.Waited != 0 || f.MeanWaitMs != 0 {
		t.Fatalf("%+v", f)
	}
}
