package evalbench

import (
	"testing"
)

// TestWaitTallyShares: the sampler's rows count by state, and the active ones
// by wait event, a session on the CPU named so, the top ten kept.
func TestWaitTallyShares(t *testing.T) {
	var w waitTally
	rows := []activityRow{
		{"active", "", ""}, {"active", "", ""},
		{"active", "IO", "WALSync"}, {"active", "IO", "WALSync"}, {"active", "IO", "WALSync"},
		{"active", "Lock", "transactionid"},
		{"idle", "Client", "ClientRead"}, {"idle in transaction", "Client", "ClientRead"},
	}
	w.add(rows)
	w.add(nil)
	got := w.figures()
	if got.Samples != 2 || got.BackendSamples != 8 || got.ActiveSamples != 6 {
		t.Fatalf("%+v, want 2 samples, 8 backend, 6 active", got)
	}
	if got.ByState["idle"] != 1 || got.ByState["active"] != 6 {
		t.Errorf("by state %v", got.ByState)
	}
	if len(got.Waits) != 3 || got.Waits[0].Event != "IO:WALSync" || got.Waits[0].Samples != 3 || got.Waits[0].Share != 0.5 {
		t.Errorf("waits %+v, want WALSync first at half", got.Waits)
	}
	if got.Waits[1].Event != "on_cpu" || got.Waits[1].Samples != 2 {
		t.Errorf("waits %+v, want on_cpu second", got.Waits)
	}
}

// TestWALDelta: the figures are the end less the start, and a column the
// server does not keep is left out.
func TestWALDelta(t *testing.T) {
	from := map[string]float64{"wal_records": 10, "wal_bytes": 1000, "wal_sync": 2}
	to := map[string]float64{"wal_records": 30, "wal_bytes": 5000, "wal_sync": 5}
	got := walDelta(from, to)
	if got.Records != 20 || got.Bytes != 4000 || got.Syncs == nil || *got.Syncs != 3 || got.SyncMs != nil {
		t.Errorf("%+v, want 20 records, 4000 bytes, 3 syncs, no sync time", got)
	}
}
