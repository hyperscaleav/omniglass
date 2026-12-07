package storage_test

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

func TestAKeysPartitionIsStableAndInRange(t *testing.T) {
	t.Parallel()
	k := storage.SystemKey("0e1f6a52-2c0b-4d1e-9d9a-7a4b1c6f2e10")
	want := storage.PartitionOf(k)
	if want < 0 || want >= storage.PartitionCount {
		t.Fatalf("partition %d outside [0, %d)", want, storage.PartitionCount)
	}
	for range 10 {
		if got := storage.PartitionOf(k); got != want {
			t.Fatalf("partition moved from %d to %d", want, got)
		}
	}
	if storage.PartitionOf(storage.FleetKey()) < 0 {
		t.Fatal("the fleet key has no partition")
	}
}

func TestKeysSpreadAcrossPartitions(t *testing.T) {
	t.Parallel()
	seen := map[int]bool{}
	for i := range 2000 {
		seen[storage.PartitionOf(storage.SystemKey(fmt.Sprintf("system-%d", i)))] = true
	}
	if len(seen) != storage.PartitionCount {
		t.Errorf("2000 keys reached %d of %d partitions", len(seen), storage.PartitionCount)
	}
}
