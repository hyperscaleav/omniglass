package evalbench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/statebench"
)

// mergeRun is a run report on the VM class, with the commit round trip rtt.
func mergeRun(name string, wall bool, rtt float64) Report {
	return Report{GeneratedBy: "make eval-bench (internal/evalbench)", Date: "2026-12-07", Measurement: wall,
		Host: Host{Host: statebench.Host{CPU: "QEMU Virtual CPU version 2.5+", Cores: 8, MemGiB: 15.62}, Postgres: "18.7 (Debian 18.7-1.pgdg13+5)",
			PostgresSettings: map[string]string{"synchronous_commit": "on", "synchronous_standby_names": "FIRST 1 (standby1)"}, CommitRoundTripMs: rtt},
		Candidates: []Candidate{{Name: name, Digest: Digest{SHA256: "a1c8c76d796a"}}}}
}

// Merging the same runs twice writes the same bytes: the merge is the
// generator of the page's file, so a rerun over unchanged runs is no diff.
func TestMergeIsDeterministic(t *testing.T) {
	t.Parallel()
	in := []SectionInput{
		{SectionSingle, []Report{mergeRun("per-mark-serial", true, 2.35), mergeRun("owner-map", true, 2.46)}},
		{SectionDrops, []Report{mergeRun("wake-carried", true, 2.32)}},
		{SectionReplicas, []Report{mergeRun("set-batch-skip", true, 2.43)}},
		{SectionCorrectness, []Report{mergeRun("per-mark-serial", false, 2.1)}},
	}
	dir := t.TempDir()
	var files [2][]byte
	for i := range files {
		m, err := Merge(in, "VM", "a second VM")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "eval-bench.json")
		if err := WriteMerged(path, m); err != nil {
			t.Fatal(err)
		}
		if files[i], err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(files[0], files[1]) {
		t.Fatalf("two merges of the same runs differ:\n%s\n%s", files[0], files[1])
	}
	m, _ := Merge(in, "VM", "a second VM")
	if want := "8 cores, 16 GiB VM, Postgres 18.7, a synchronous standby on a second VM, commit round trip 2.3 ms"; m.HostClass.Summary != want {
		t.Fatalf("host class %q, want %q", m.HostClass.Summary, want)
	}
	var ids []string
	for _, s := range m.Sections {
		ids = append(ids, s.ID)
		if s.Measurement != (s.ID != SectionCorrectness) {
			t.Errorf("section %s: measurement %v; only the simulated correctness run is no measurement", s.ID, s.Measurement)
		}
	}
	if strings.Join(ids, ",") != strings.Join(SectionOrder(), ",") || len(m.Sections[0].Runs) != 2 || len(m.Notes) == 0 {
		t.Fatalf("sections %v, %d single-replica runs, %d notes; want every section in order, both runs and the notes", ids, len(m.Sections[0].Runs), len(m.Notes))
	}
}

// A run from another host class, or an unknown section, is refused: one
// file holds one class.
func TestMergeRefusesAMixedHostClass(t *testing.T) {
	t.Parallel()
	other := mergeRun("set-batch", true, 0.4)
	other.Host.Cores = 12
	if _, err := Merge([]SectionInput{{SectionSingle, []Report{mergeRun("per-mark-serial", true, 2.35), other}}}, "", ""); err == nil || !strings.Contains(err.Error(), "one host class") {
		t.Fatalf("a 12-core run beside an 8-core one: %v, want refused", err)
	}
	if _, err := Merge([]SectionInput{{"fastest", []Report{mergeRun("per-mark-serial", true, 2.35)}}}, "", ""); err == nil {
		t.Fatal("an unknown section was merged")
	}
	if _, err := Merge([]SectionInput{{SectionSingle, nil}}, "", ""); err == nil {
		t.Fatal("a section with no run was merged")
	}
}
