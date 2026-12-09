package capacity

// CostState says whether a unit cost has a measured value behind it. Bench
// rows may be absent for a release; the page says "not yet calibrated" for
// those rather than showing a zero that reads as free.
type CostState string

const (
	// Calibrated means the numbers came from a bench or baseline row.
	Calibrated CostState = "calibrated"
	// Missing means no row exists; every numeric field is 0 and meaningless.
	Missing CostState = "missing"
)

// HostClass is the machine a cost was measured on. Costs transfer to another
// host only by scaling, so every cost row names the class it was measured on.
type HostClass struct {
	// Name is a short label, for example "4 cores, 8 GiB, NVMe".
	Name     string
	Cores    int
	RAMBytes int64
	// Storage describes the disk (for example "nvme"): the I/O costs are
	// meaningful only against the same kind.
	Storage string
}

// OperationCost is the cost of one operation of one kind in one window class.
// The bench reports it per evaluation; live attribution reports it per rule.
type OperationCost struct {
	// Kind is the rule kind (or other operation kind) the row prices.
	Kind string
	// WindowClass is the shape of the rule's window (none, short, long): the
	// same kind costs different amounts depending on how much it reads back.
	WindowClass string
	// Millicores is the CPU the operation occupies at one per second, which
	// equals CPU milliseconds per operation. 1000 is one whole core.
	Millicores float64
	// Statements is database statements issued per operation.
	Statements float64
	// WALBytes is write-ahead log written per operation; it bounds
	// replication and disk write rate.
	WALBytes float64
	// IOBytes is bytes read or written by the database per operation, WAL
	// excluded.
	IOBytes float64
	// WallMs is the time one operation holds its worker, in milliseconds:
	// the CPU plus the waits on the database. A queue's service time is this,
	// not the CPU, since a worker waiting on the database serves nothing
	// else. 0 when the row has no measured wall time.
	WallMs float64
	State  CostState
	Host   HostClass
}

// EntityCost is the memory one held entity occupies, for example a binding,
// an evaluation-key map entry or a fingerprint. Memory is sized by entity
// count, not by rate.
type EntityCost struct {
	Entity   string
	RAMBytes float64
	State    CostState
	Host     HostClass
}

// RetentionCost is the disk one retained sample of a kind occupies per day of
// retention, compression and indexes included. Disk grows with samples kept
// times this figure, bounded by the retention window.
type RetentionCost struct {
	Kind        string
	BytesPerDay float64
	State       CostState
	Host        HostClass
}

// UnitCosts is the whole cost table one model run reads.
type UnitCosts struct {
	Operations []OperationCost
	Entities   []EntityCost
	Retention  []RetentionCost
}
