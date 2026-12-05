package statebench

// Home is one place a piece of state can live, as one configuration the bench
// measures, with what that configuration promises. The promises are the
// stores' documented behaviour, held here beside the configuration the bench
// runs so the page renders both from one file.
type Home struct {
	ID       string `json:"id"`
	Store    string `json:"store"`
	Storage  string `json:"storage"`
	Replicas int    `json:"replicas"`
	// Default is false for a configuration measured only for comparison.
	Default               bool   `json:"default"`
	Durability            string `json:"durability"`
	SurvivesServerRestart string `json:"survives_server_restart"`
	SurvivesNATSRestart   string `json:"survives_nats_restart"`
	VisibleToReplicas     string `json:"visible_to_replicas"`
	Consistency           string `json:"consistency"`
	CostDriver            string `json:"cost_driver"`
}

// OpInfo says what one measured operation does.
type OpInfo struct {
	ID    string `json:"id"`
	About string `json:"about"`
}

// The homes' ids.
const (
	HomePostgres   = "postgres"
	HomeFileR1     = "jetstream-file-r1"
	HomeFileSyncR1 = "jetstream-file-sync-r1"
	HomeMemoryR1   = "jetstream-memory-r1"
	HomeFileR3     = "jetstream-file-r3"
	HomeProcess    = "process-memory"
)

// Homes is every configuration the bench measures, in the page's order.
func Homes() []Home {
	return []Home{
		{
			ID: HomePostgres, Store: "Postgres", Storage: "table, synchronous_commit on", Replicas: 1, Default: true,
			Durability:            "WAL flushed to disk (fsync) before the commit returns",
			SurvivesServerRestart: "yes",
			SurvivesNATSRestart:   "yes",
			VisibleToReplicas:     "yes",
			Consistency:           "transactional: atomic with every other row in the same transaction",
			CostDriver:            "a commit: a round trip, the WAL record and its fsync",
		},
		{
			ID: HomeFileR1, Store: "JetStream", Storage: "file", Replicas: 1, Default: true,
			Durability:            "written to the store's files; fsynced every 2 minutes by default, not per write",
			SurvivesServerRestart: "yes, with its store directory (today the bus is embedded, so a server restart is a NATS restart)",
			SurvivesNATSRestart:   "yes after a clean stop or a process crash; a host crash can lose writes since the last sync",
			VisibleToReplicas:     "yes, to every server on the bus",
			Consistency:           "one leader per bucket or stream orders writes; compare-and-swap on a key's revision",
			CostDriver:            "a round trip to the leader and an append to a block file",
		},
		{
			ID: HomeFileSyncR1, Store: "JetStream", Storage: "file, sync every write", Replicas: 1, Default: false,
			Durability:            "fsynced before the write is acknowledged (sync_interval: always); measured to compare like for like with Postgres",
			SurvivesServerRestart: "yes, with its store directory",
			SurvivesNATSRestart:   "yes, including a host crash",
			VisibleToReplicas:     "yes, to every server on the bus",
			Consistency:           "as file storage",
			CostDriver:            "a round trip, an append and its fsync",
		},
		{
			ID: HomeMemoryR1, Store: "JetStream", Storage: "memory", Replicas: 1, Default: true,
			Durability:            "none: held in the NATS server's memory",
			SurvivesServerRestart: "no (today the bus is embedded in the server)",
			SurvivesNATSRestart:   "no",
			VisibleToReplicas:     "yes, to every server on the bus",
			Consistency:           "as file storage",
			CostDriver:            "a round trip to the leader",
		},
		{
			ID: HomeFileR3, Store: "JetStream", Storage: "file", Replicas: 3, Default: true,
			Durability:            "acknowledged once a quorum of the 3 servers holds it, each syncing on its own interval",
			SurvivesServerRestart: "yes: the cluster outlives any one server",
			SurvivesNATSRestart:   "yes, while a quorum (2 of 3) is up",
			VisibleToReplicas:     "yes, to every server on the bus",
			Consistency:           "Raft: the leader commits on quorum; a direct get may be served by a follower and lag",
			CostDriver:            "a round trip to the leader plus a quorum round of replication",
		},
		{
			ID: HomeProcess, Store: "Process memory", Storage: "a mutex-guarded map", Replicas: 1, Default: true,
			Durability:            "none",
			SurvivesServerRestart: "no",
			SurvivesNATSRestart:   "yes (it never touched the bus)",
			VisibleToReplicas:     "no: each replica holds its own",
			Consistency:           "one process only; another replica's copy can disagree",
			CostDriver:            "a lock and a map lookup",
		},
	}
}

// The operations' ids.
const (
	OpUpsert      = "upsert"
	OpUpsertBatch = "upsert-batch"
	OpGet         = "get"
	OpPut         = "put"
	OpCAS         = "cas"
	OpPublish     = "publish"
	OpFetch       = "fetch"
)

// Ops says what each measured operation does, in the page's order.
func Ops() []OpInfo {
	return []OpInfo{
		{OpUpsert, "Postgres: one INSERT ... ON CONFLICT DO UPDATE of an existing key, one per transaction"},
		{OpUpsertBatch, "Postgres: one statement upserting a batch of keys in one transaction; latency per transaction, throughput and bytes per row"},
		{OpPut, "JetStream KV put (history 1), or a map write; acknowledged before the next"},
		{OpGet, "a point read of one key (Postgres by primary key, JetStream KV get, map lookup)"},
		{OpCAS, "JetStream KV update on the key's last revision (compare-and-swap), the way ownership is taken"},
		{OpPublish, "a publish to a stream with MaxMsgsPerSubject 1 (a coalesced mark), acknowledged before the next"},
		{OpFetch, "a durable pull consumer fetching a batch of marks and acknowledging it (ack-all, one double ack per batch); latency per fetch, throughput per mark"},
	}
}
