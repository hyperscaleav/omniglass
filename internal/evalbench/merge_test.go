package evalbench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/statebench"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// mergeRun is a run report on the VM class, with the commit round trip rtt,
// one candidate per name, every digest the same.
func mergeRun(name string, wall bool, rtt float64, more ...string) Report {
	clock := ClockSim
	if wall {
		clock = ClockWall
	}
	r := Report{GeneratedBy: "make eval-bench (internal/evalbench)", Date: "2026-12-07", Measurement: wall, DigestVersion: DigestVersion,
		Host: Host{Host: statebench.Host{CPU: "QEMU Virtual CPU version 2.5+", Cores: 8, MemGiB: 15.62}, Postgres: "18.7 (Debian 18.7-1.pgdg13+5)",
			PostgresSettings: map[string]string{"synchronous_commit": "on", "synchronous_standby_names": "FIRST 1 (standby1)"}, CommitRoundTripMs: rtt},
		Settings: Settings{Clock: clock, CalcEvery: 1, SweepEvery: 5}}
	for _, n := range append([]string{name}, more...) {
		r.Candidates = append(r.Candidates, Candidate{Name: n, Digest: Digest{SHA256: "a1c8c76d796a"}})
	}
	return r
}

// capacityRun is a capacity run on the VM class: results, no candidates.
func capacityRun(rtt float64) Report {
	r := mergeRun("production", true, rtt)
	r.Candidates = nil
	r.Capacity = []CapacityResult{{Candidate: "production", Replicas: 1, LargestHeld: 3000}}
	return r
}

// standardRun is a capacity run of a fleet of one standard.
func standardRun(standard string, rtt float64) Report {
	r := capacityRun(rtt)
	r.Settings.Standard = standard
	return r
}

// checkOf is the merged digest check of candidate name in section id.
func checkOf(t *testing.T, m Merged, id, name string) Candidate {
	t.Helper()
	for _, s := range m.Sections {
		if s.ID != id {
			continue
		}
		for _, r := range s.Runs {
			for _, c := range r.Candidates {
				if c.Name == name {
					return c
				}
			}
		}
	}
	t.Fatalf("no %s in section %s", name, id)
	return Candidate{}
}

// The merge recomputes every digest check against per-mark-serial and
// never trusts the one a run stored: a stored match on a digest that
// differs reads mismatch, a stored void on one that matches reads match.
func TestMergeRecomputesTheDigestCheck(t *testing.T) {
	t.Parallel()
	run := mergeRun("set-batch", true, 2.3, "per-mark-serial", "eval-key-map", "due-marks")
	run.Candidates[0].DigestCheck = DigestCheck{Result: DigestBaseline}
	run.Candidates[1].DigestCheck = DigestCheck{Result: DigestMatch}
	run.Candidates[2].Digest.SHA256 = "different"
	run.Candidates[2].DigestCheck = DigestCheck{Result: DigestMatch}
	run.Candidates[3].DigestCheck = DigestCheck{Result: DigestVoid, Reason: "stored"}
	in := []SectionInput{{ID: SectionSingle, Reports: []Report{run}}}
	m, err := Merge(in, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"per-mark-serial": DigestBaseline, "set-batch": DigestMatch, "eval-key-map": DigestMismatch, "due-marks": DigestMatch} {
		if got := checkOf(t, m, SectionSingle, name).DigestCheck; got.Result != want || got.Reason != "" {
			t.Errorf("%s: check %+v, want %s", name, got, want)
		}
	}
	if in[0].Reports[0].Candidates[2].DigestCheck.Result != DigestMatch {
		t.Error("the merge wrote its check into the caller's report")
	}
	if got := m.Sections[0].DigestBaseline; !strings.Contains(got, "per-mark-serial in this section") {
		t.Errorf("digest baseline %q, want this section's per-mark-serial named", got)
	}
}

// Lag voids a comparison only on the wall clock, and only past the run's
// hold margin, whichever side lagged.
func TestMergeVoidsOnlyAWallRunLaggingPastTheMargin(t *testing.T) {
	t.Parallel()
	wall := mergeRun("per-mark-serial", true, 2.3, "set-batch", "eval-key-map")
	wall.Candidates[0].BehindMaxS = 9.5 // inside the 10 s margin
	wall.Candidates[2].BehindMaxS = 16.8
	sim := mergeRun("per-mark-serial", false, 2.1, "set-batch")
	sim.Candidates[0].BehindMaxS = 563
	m, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{wall}}, {ID: SectionCorrectness, Reports: []Report{sim}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkOf(t, m, SectionSingle, "set-batch").DigestCheck; got.Result != DigestMatch {
		t.Errorf("a baseline 9.5 s behind with a 10 s margin: %+v, want match", got)
	}
	if got := checkOf(t, m, SectionSingle, "eval-key-map").DigestCheck; got.Result != DigestVoid || !strings.Contains(got.Reason, "eval-key-map fell 16.80 s") {
		t.Errorf("a candidate 16.8 s behind on the wall clock: %+v, want void naming it", got)
	}
	if got := checkOf(t, m, SectionCorrectness, "set-batch").DigestCheck; got.Result != DigestMatch {
		t.Errorf("a simulated-clock baseline 563 s behind: %+v, want match (lag is no condition there)", got)
	}
}

// A section that ran no per-mark-serial is held to another wall-clock
// section's, named in its baseline note; a simulated-clock section's is
// never borrowed, and with none to borrow the merge refuses.
func TestMergeBorrowsAWallBaselineForASectionWithout(t *testing.T) {
	t.Parallel()
	later := mergeRun("eval-key-map", true, 2.4, "wake-carried")
	later.Candidates[1].Digest.SHA256 = "different"
	in := []SectionInput{
		{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.3, "set-batch"), later}},
		{ID: SectionDrops, Reports: []Report{mergeRun("wake-carried", true, 2.3)}},
		{ID: SectionCorrectness, Reports: []Report{mergeRun("per-mark-serial", false, 2.1)}},
	}
	m, err := Merge(in, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkOf(t, m, SectionSingle, "eval-key-map").DigestCheck; got.Result != DigestMatch {
		t.Errorf("eval-key-map, a second run of the section: %+v, want match against the section's per-mark-serial", got)
	}
	if got := checkOf(t, m, SectionSingle, "wake-carried").DigestCheck; got.Result != DigestMismatch {
		t.Errorf("wake-carried with a digest of its own: %+v, want mismatch", got)
	}
	if got := checkOf(t, m, SectionDrops, "wake-carried").DigestCheck; got.Result != DigestMatch {
		t.Errorf("the wake-drops run: %+v, want match against the one-replica per-mark-serial", got)
	}
	if got := m.Sections[1].DigestBaseline; !strings.Contains(got, "per-mark-serial of the One replica section") {
		t.Errorf("wake-drops baseline %q, want the One replica section named", got)
	}
	_, err = Merge([]SectionInput{{ID: SectionDrops, Reports: []Report{mergeRun("wake-carried", true, 2.3)}}, {ID: SectionCorrectness, Reports: []Report{mergeRun("per-mark-serial", false, 2.1)}}}, "", "")
	if err == nil || !strings.Contains(err.Error(), "ran no per-mark-serial") {
		t.Fatalf("a section with only a simulated-clock per-mark-serial to borrow: %v, want refused", err)
	}
}

// Digests of two versions are never compared: a section mixing them, and
// a section with only a baseline of another version to borrow, are refused.
func TestMergeRefusesToCompareDigestVersions(t *testing.T) {
	t.Parallel()
	old := func(r Report) Report { r.DigestVersion = 0; return r }
	cases := map[string][]SectionInput{
		"mixed in a section": {{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.3), old(mergeRun("set-batch", true, 2.3))}}},
		"borrowed of another version": {
			{ID: SectionSingle, Reports: []Report{old(mergeRun("per-mark-serial", true, 2.3))}},
			{ID: SectionDrops, Reports: []Report{mergeRun("wake-carried", true, 2.3)}},
		},
	}
	for name, in := range cases {
		if _, err := Merge(in, "", ""); err == nil || !strings.Contains(err.Error(), "version") {
			t.Errorf("%s: %v, want refused for the digest version", name, err)
		}
	}
	if _, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{old(mergeRun("per-mark-serial", true, 2.3, "set-batch"))}}}, "", ""); err != nil {
		t.Errorf("one section all of an older version: %v, want merged", err)
	}
}

// Merging the same runs twice writes the same bytes: the merge is the
// generator of the page's file, so a rerun over unchanged runs is no diff.
func TestMergeIsDeterministic(t *testing.T) {
	t.Parallel()
	in := []SectionInput{
		{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.35), mergeRun("eval-key-map", true, 2.46)}},
		{ID: SectionDrops, Reports: []Report{mergeRun("wake-carried", true, 2.32)}},
		{ID: SectionReplicas, Reports: []Report{mergeRun("set-batch-skip", true, 2.43)}},
		{ID: SectionCapacity, Reports: []Report{capacityRun(2.3)}},
		{ID: SectionNoActions, Reports: []Report{mergeRun("per-mark-serial", true, 2.3, "production")}},
		{ID: SectionCorrectness, Reports: []Report{mergeRun("per-mark-serial", false, 2.1)}},
		standardsInput(standardRun("classroom/small", 2.5)),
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
	if _, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.35), other}}}, "", ""); err == nil || !strings.Contains(err.Error(), "one host class") {
		t.Fatalf("a 12-core run beside an 8-core one: %v, want refused", err)
	}
	if _, err := Merge([]SectionInput{{ID: "fastest", Reports: []Report{mergeRun("per-mark-serial", true, 2.35)}}}, "", ""); err == nil {
		t.Fatal("an unknown section was merged")
	}
	if _, err := Merge([]SectionInput{{ID: SectionSingle, Reports: nil}}, "", ""); err == nil {
		t.Fatal("a section with no run was merged")
	}
}

// A run with no action rules leaves no deliveries, so its digest is held to a
// per-mark-serial of its own, never to a run that had them (#3354).
func TestMergeHoldsARunWithoutActionsToItsOwnBaseline(t *testing.T) {
	t.Parallel()
	with := mergeRun("per-mark-serial", true, 2, "production")
	bare := mergeRun("production", true, 2)
	_, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{with}}, {ID: SectionNoActions, Reports: []Report{bare}}}, "", "")
	if err == nil || !strings.Contains(err.Error(), SectionNoActions) {
		t.Fatalf("a no_actions section with no per-mark-serial merged (%v), want it refused", err)
	}
	bare = mergeRun("per-mark-serial", true, 2, "production")
	bare.Candidates[1].Digest.SHA256 = "no-deliveries"
	bare.Candidates[0].Digest.SHA256 = "no-deliveries"
	m, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{with}}, {ID: SectionNoActions, Reports: []Report{bare}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkOf(t, m, SectionNoActions, "production").DigestCheck.Result; got != DigestMatch {
		t.Errorf("production without actions = %s, want match against its own section's baseline", got)
	}
}

func TestMergeNamesTheCandidatesInCode(t *testing.T) {
	t.Parallel()
	m, err := Merge([]SectionInput{{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.3)}}}, "VM", "a second VM")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(m.CandidatesInCode, ","), strings.Join(storage.EvaluatorNames(), ","); got != want || want == "" {
		t.Fatalf("candidates_in_code %q, want storage.EvaluatorNames %q", got, want)
	}
}

// The standards section holds the campaign's runs, one standard each (#3618):
// capacity steps with no candidate digest, so nothing is held to a baseline,
// and a run that names no standard is refused, since a curve is read by its
// standard.
func TestMergeTakesTheStandardsCampaign(t *testing.T) {
	t.Parallel()
	small := standardRun("classroom/small", 2)
	if _, err := Merge([]SectionInput{standardsInput(small)}, "VM", ""); err != nil {
		t.Fatalf("a standards run of classroom/small: %v", err)
	}
	mixed := capacityRun(2)
	if _, err := Merge([]SectionInput{standardsInput(small, mixed)}, "VM", ""); err == nil || !strings.Contains(err.Error(), "standard") {
		t.Fatalf("a run of the scenario's mix in the standards section: %v, want refused", err)
	}
	if got := SectionOrder(); got[len(got)-1] != SectionStandards {
		t.Fatalf("section order %v, want standards last so the shipped sections keep their place", got)
	}
}
