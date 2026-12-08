package storage

import "hash/fnv"

// PartitionCount is how many partitions evaluation keys hash into (#3249): a
// fixed set of buckets, the unit a holder's lease and a wake's NATS subject
// are both per. It is the one place the count is set; changing it moves keys
// between partitions, so it is a constant, not a setting.
const PartitionCount = 64

// PartitionOf is the partition an evaluation key hashes into: FNV-1a of the
// key's rendering, mod PartitionCount. Stable across processes and releases.
func PartitionOf(k EvalKey) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(k.String()))
	return int(h.Sum32() % PartitionCount)
}

// PartitionHolder is an EvaluationHolder that also says which partitions it
// holds. The placement leader (#3269) will implement it from its leases; until
// then a node holds every partition (soleHolder) or the split a test injects.
type PartitionHolder interface {
	HeldPartitions() (parts []int, all bool)
}

// HeldPartitions is the partitions this process's evaluation seam holds now,
// all true when it holds every one. A holder that does not say (a key-list
// holder such as the bench's static split) holds none that can be named, so its
// wakes reach it through the due marks alone.
func (p *PG) HeldPartitions() (parts []int, all bool) {
	if h, ok := p.evaluationHolder().(PartitionHolder); ok {
		return h.HeldPartitions()
	}
	if _, all := p.evaluationHolder().Held(); all {
		return nil, true
	}
	return nil, false
}

// HeldPartitions: soleHolder holds every partition.
func (o soleHolder) HeldPartitions() ([]int, bool) { return nil, true }

// SampleFingerprint is the text a sample's value is fingerprinted and compared
// by, the one a carried wake and a value read back from Postgres must share.
func SampleFingerprint(v any) string { return sampleText(v) }
