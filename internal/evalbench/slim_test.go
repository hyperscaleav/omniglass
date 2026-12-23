package evalbench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// testRef is where the tests say a standards run's full report is kept.
const testRef = "refs/bench/test:bench/test"

// standardsInput is the standards section of rs, each run's full report
// said to be kept under testRef with a made-up hash.
func standardsInput(rs ...Report) SectionInput {
	in := SectionInput{ID: SectionStandards, Reports: rs}
	for i := range rs {
		sum := sha256.Sum256([]byte{byte(i)})
		in.Stored = append(in.Stored, StoredReport{Ref: testRef + "/" + string(rune('a'+i)) + ".json", SHA256: hex.EncodeToString(sum[:])})
	}
	return in
}

// fullStandardRun is a standards run with a step that carries the figures a
// slim copy drops (lateness, queues, backlogs, alarm changes) and a pipeline
// phase with every field set.
func fullStandardRun() Report {
	r := standardRun("classroom/small", 2.3)
	r.Settings.Scenario, r.Settings.ChurnRate, r.Settings.Stream.FaultRate = "university", 2, 3
	r.Host.SpeedLoopNanos = 5e6
	r.Host.PostgresSettings["shared_buffers"] = "4GB"
	r.Build = Build{Commit: "abc", EvaluatorHash: "def", EvaluatorFiles: 7}
	r.NotMeasured = []Omission{{"x", "y"}}
	stop := 2000
	r.Capacity = []CapacityResult{{Candidate: "production", Replicas: 1, LargestHeld: 1000, StopsHoldingAt: &stop, FallsLateAt: 2000,
		Next: &Bottleneck{Systems: 2000, Phase: "evaluation", Reason: "the backlog grew", LagRatio: 2, DBMsPerS: map[string]float64{"calc": 3}},
		Steps: []CapacityStep{{Systems: 1000, Units: 9, Series: 10, Held: true, Verdict: "held", KeptUp: true, WallSeconds: 1800, WarmupSeconds: 600,
			TickBusyShare: 0.5, SweepBusyShare: 0.1,
			Members:      MembersPerSystem{Systems: 1000, Mean: 19, Min: 18, Max: 20, Distribution: []MemberCount{{18, 500}, {20, 500}}},
			Lateness:     []KindLateness{{Kind: "system_calc", LimitMs: 3000, Met: true}},
			Queues:       []StepQueue{{Queue: "evaluation", Met: true}},
			Backlogs:     []StepBacklog{{Queue: "ingest"}},
			AlarmChanges: []RuleChanges{{Kind: "component", Rule: "battery-low", Opened: 1}},
			DBMsPerS:     map[string]float64{"calc": 3},
			PipelinePhases: []PipelinePhase{{Phase: "event_pass", Passes: 3, WallMs: 4.5,
				Evaluations: map[string]int64{"component_event": 1}, Transitions: map[string]int64{"component_event": 2},
				Units: map[string]int64{"component_event": 3}, Visited: map[string]int64{"component_event": 4}, Skips: map[string]int64{"component_event": 5},
				Statements: 6, DBMs: 7.5, Commits: 8, CommitMs: 9.5}}}}}}
	return r
}

// asJSON is v marshaled and read back as plain maps and slices.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// writtenSections is the file WriteMerged writes for m, each section as it
// was written.
func writtenSections(t *testing.T, m Merged) map[string]json.RawMessage {
	t.Helper()
	p := filepath.Join(t.TempDir(), "eval-bench.json")
	if err := WriteMerged(p, m); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Sections []json.RawMessage `json:"sections"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	out := map[string]json.RawMessage{}
	for _, raw := range f.Sections {
		var s struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		out[s.ID] = raw
	}
	return out
}

// A standards run is written slim (#3618): the figures the page and the
// cost model read stay at their paths, the rest is dropped, and the run
// names where its full report is kept and the SHA-256 of the bytes read.
func TestMergeWritesAStandardsRunSlim(t *testing.T) {
	t.Parallel()
	full := fullStandardRun()
	b, err := json.MarshalIndent(full, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "small.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	r, sum, err := ReadReport(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(b); sum != hex.EncodeToString(want[:]) {
		t.Fatalf("ReadReport hash %s, want the SHA-256 of the file's bytes", sum)
	}
	ref := "refs/bench/test:bench/test/small.json"
	m, err := Merge([]SectionInput{{ID: SectionStandards, Reports: []Report{r}, Stored: []StoredReport{{Ref: ref, SHA256: sum}}}}, "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	var sec struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal(writtenSections(t, m)[SectionStandards], &sec); err != nil {
		t.Fatal(err)
	}
	run := sec.Runs[0]
	if run["report_sha256"] != sum || run["report_ref"] != ref {
		t.Errorf("report_sha256 %v, report_ref %v; want %s, %s", run["report_sha256"], run["report_ref"], sum, ref)
	}
	for _, k := range []string{"fleet", "candidates", "not_measured", "accounting_overhead", "generated_by"} {
		if _, ok := run[k]; ok {
			t.Errorf("the slim run keeps %s", k)
		}
	}
	host := run["host"].(map[string]any)
	if _, ok := host["kernel"]; ok {
		t.Error("the slim host keeps the kernel")
	}
	if got := host["postgres_settings"]; !reflect.DeepEqual(got, map[string]any{"synchronous_commit": "on", "synchronous_standby_names": "FIRST 1 (standby1)"}) {
		t.Errorf("postgres_settings %v, want only the two the merge reads", got)
	}
	settings := run["settings"].(map[string]any)
	if settings["standard"] != "classroom/small" || settings["scenario"] != "university" || settings["churn_rate"] != 2.0 ||
		settings["stream"].(map[string]any)["fault_rate"] != 3.0 {
		t.Errorf("settings %v, want the standard, scenario and both dials", settings)
	}
	if _, ok := settings["candidates"]; ok {
		t.Error("the slim settings keep the candidates")
	}
	if got, want := run["build"], asJSON(t, full.Build); !reflect.DeepEqual(got, want) {
		t.Errorf("build %v, want %v", got, want)
	}
	c := run["capacity"].([]any)[0].(map[string]any)
	if c["largest_held_systems"] != 1000.0 || c["stops_holding_at_systems"] != 2000.0 || c["falls_late_at_systems"] != 2000.0 {
		t.Errorf("capacity %v, want the curve's marks", c)
	}
	if got := c["bottleneck"]; !reflect.DeepEqual(got, map[string]any{"phase": "evaluation", "reason": "the backlog grew"}) {
		t.Errorf("bottleneck %v, want only what gave out and why", got)
	}
	step := c["steps"].([]any)[0].(map[string]any)
	for _, k := range []string{"lateness", "queues", "backlogs", "alarm_changes_by_rule", "db_ms_per_s", "calc_tick_lag", "units"} {
		if _, ok := step[k]; ok {
			t.Errorf("the slim step keeps %s", k)
		}
	}
	for k, want := range map[string]any{"systems": 1000.0, "held": true, "verdict": "held", "kept_up": true, "wall_seconds": 1800.0,
		"warmup_seconds": 600.0, "tick_busy_share": 0.5, "sweep_busy_share": 0.1} {
		if step[k] != want {
			t.Errorf("step %s = %v, want %v", k, step[k], want)
		}
	}
	if got := step["members_per_system"]; !reflect.DeepEqual(got, map[string]any{"systems": 1000.0, "mean": 19.0, "min": 18.0, "max": 20.0}) {
		t.Errorf("members_per_system %v, want the count, mean, fewest and most", got)
	}
	if got, want := step["pipeline_phases"], asJSON(t, full.Capacity[0].Steps[0].PipelinePhases); !reflect.DeepEqual(got, want) {
		t.Errorf("pipeline_phases %v, want every field of %v", got, want)
	}
}

// A standards section with no ref for a run is refused: a slim run that
// does not say where its full report is would be a run nobody can check.
func TestMergeRefusesAStandardsRunWithNoRef(t *testing.T) {
	t.Parallel()
	in := standardsInput(standardRun("classroom/small", 2), standardRun("classroom/large", 2))
	cases := map[string]SectionInput{
		"no refs":      {ID: SectionStandards, Reports: in.Reports},
		"one too few":  {ID: SectionStandards, Reports: in.Reports, Stored: in.Stored[:1]},
		"an empty ref": {ID: SectionStandards, Reports: in.Reports, Stored: []StoredReport{in.Stored[0], {SHA256: in.Stored[1].SHA256}}},
		"no hash":      {ID: SectionStandards, Reports: in.Reports, Stored: []StoredReport{in.Stored[0], {Ref: in.Stored[1].Ref}}},
	}
	for name, s := range cases {
		if _, err := Merge([]SectionInput{s}, "VM", ""); err == nil || !strings.Contains(err.Error(), "full report") {
			t.Errorf("%s: %v, want refused for where its full report is", name, err)
		}
	}
}

// Slimming touches the standards section only: every other section is
// written as it is without one.
func TestSlimmingLeavesTheOtherSectionsAlone(t *testing.T) {
	t.Parallel()
	others := []SectionInput{
		{ID: SectionSingle, Reports: []Report{mergeRun("per-mark-serial", true, 2.3)}},
		{ID: SectionCapacity, Reports: []Report{fullStandardRun()}},
	}
	others[1].Reports[0].Settings.Standard = ""
	without, err := Merge(others, "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	with, err := Merge(append(others, standardsInput(fullStandardRun())), "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	a, b := writtenSections(t, without), writtenSections(t, with)
	for _, id := range []string{SectionSingle, SectionCapacity} {
		if !bytes.Equal(a[id], b[id]) {
			t.Errorf("section %s differs with a standards section beside it", id)
		}
	}
	var capRun struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal(b[SectionCapacity], &capRun); err != nil {
		t.Fatal(err)
	}
	if _, ok := capRun.Runs[0]["not_measured"]; !ok {
		t.Error("the capacity section's run was slimmed")
	}
}

// reportsEnv names a directory holding the standards runs' full reports,
// for the check below when the git ref is not fetched.
const reportsEnv = "OMNIGLASS_BENCH_REPORTS"

// fullReport is the bytes of the report kept at ref ("<git ref>:<path>"):
// from the directory reportsEnv names, by file name, else from git.
func fullReport(ref string) ([]byte, error) {
	if dir := os.Getenv(reportsEnv); dir != "" {
		return os.ReadFile(filepath.Join(dir, path.Base(ref)))
	}
	return exec.Command("git", "show", ref).Output()
}

// The committed file's standards section is what a merge of the full
// reports it names writes, byte for byte, and each full report still has
// the hash the file holds for it (#3618). It needs the reports: fetched
// with git, or in a directory reportsEnv names.
func TestCommittedStandardsSectionReproduces(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/src/generated/eval-bench.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Sections []json.RawMessage `json:"sections"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	var committed json.RawMessage
	var sec struct {
		ID   string `json:"id"`
		Runs []struct {
			Ref    string `json:"report_ref"`
			SHA256 string `json:"report_sha256"`
		} `json:"runs"`
	}
	for _, raw := range f.Sections {
		if err := json.Unmarshal(raw, &sec); err != nil {
			t.Fatal(err)
		}
		if sec.ID == SectionStandards {
			committed = raw
			break
		}
	}
	if committed == nil {
		t.Skip("the committed file holds no standards section")
	}
	in := SectionInput{ID: SectionStandards}
	for i, r := range sec.Runs {
		if r.Ref == "" || r.SHA256 == "" {
			t.Fatalf("run %d of the committed standards section names no full report (report_ref, report_sha256)", i)
		}
		raw, err := fullReport(r.Ref)
		if err != nil {
			gitRef, _, _ := strings.Cut(r.Ref, ":")
			if os.Getenv("CI") != "" {
				// CI fetches refs/bench/* first, so a missing report there is
				// a lost or renamed ref, never a reason to skip the check.
				t.Fatalf("the full report %s is missing in CI: %v", r.Ref, err)
			}
			t.Skipf("the full reports are not here (%s: %v): git fetch origin %s:%s, or set %s to a directory holding them", r.Ref, err, gitRef, gitRef, reportsEnv)
		}
		rep, sum, err := parseReport(raw)
		if err != nil {
			t.Fatalf("%s: %v", r.Ref, err)
		}
		if sum != r.SHA256 {
			t.Errorf("run %d: %s hashes to %s, the file holds %s", i, r.Ref, sum, r.SHA256)
		}
		in.Reports = append(in.Reports, rep)
		in.Stored = append(in.Stored, StoredReport{Ref: r.Ref, SHA256: r.SHA256})
	}
	m, err := Merge([]SectionInput{in}, "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := writtenSections(t, m)[SectionStandards]; !bytes.Equal(compact(t, got), compact(t, committed)) {
		t.Error("re-merging the full reports does not write the committed standards section")
	}
}

// compact is raw without its indentation.
func compact(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
