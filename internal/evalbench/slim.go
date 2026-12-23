package evalbench

import (
	"encoding/json"
	"fmt"
)

// The standards section is stored slim (#3618). A standards run's full
// report is tens of thousands of lines, and the campaign has dozens of runs,
// so the page's file keeps only what the page and the cost model read, at
// the same JSON paths as the full report. The full reports are kept outside
// the file (on a git ref), and each slim run names where its report is and
// the SHA-256 of its bytes, so anyone can fetch it and check it is the one.

// StoredReport is where a run's full report is kept and the SHA-256 of its
// bytes, in hex.
type StoredReport struct {
	// Ref is "<git ref>:<path>", which `git show` reads.
	Ref    string
	SHA256 string
}

// SlimRun is a standards run as the file stores it.
type SlimRun struct {
	Date string `json:"date"`
	// ReportRef and ReportSHA256 are where the full report is kept and the
	// hash of its bytes.
	ReportRef     string         `json:"report_ref"`
	ReportSHA256  string         `json:"report_sha256"`
	Measurement   bool           `json:"measurement"`
	DigestVersion int            `json:"digest_version"`
	Build         Build          `json:"build"`
	Host          SlimHost       `json:"host"`
	Settings      SlimSettings   `json:"settings"`
	Capacity      []SlimCapacity `json:"capacity"`
}

// SlimHost is the host fields the merge checks and sums up.
type SlimHost struct {
	CPU      string  `json:"cpu"`
	Cores    int     `json:"cores"`
	MemGiB   float64 `json:"memory_gib"`
	Postgres string  `json:"postgres"`
	// PostgresSettings holds only the two the merge reads, for whether the
	// primary waited on a synchronous standby.
	PostgresSettings  map[string]string `json:"postgres_settings"`
	CommitRoundTripMs float64           `json:"commit_round_trip_ms"`
	SpeedLoopNanos    float64           `json:"speed_loop_ns,omitempty"`
}

// SlimSettings is what a standards run is read by: its standard and dials.
type SlimSettings struct {
	Scenario  string     `json:"scenario,omitempty"`
	Standard  string     `json:"standard"`
	ChurnRate float64    `json:"churn_rate,omitempty"`
	Stream    SlimStream `json:"stream"`
}

// SlimStream is the stream's fault dial.
type SlimStream struct {
	FaultRate float64 `json:"fault_rate,omitempty"`
}

// SlimCapacity is a capacity result's curve: its steps and where it fell
// late, stopped holding, and what gave out.
type SlimCapacity struct {
	Candidate      string          `json:"candidate"`
	Replicas       int             `json:"replicas"`
	Steps          []SlimStep      `json:"steps"`
	FallsLateAt    int             `json:"falls_late_at_systems,omitempty"`
	CannotKeepUpAt int             `json:"cannot_keep_up_at_systems,omitempty"`
	LargestHeld    int             `json:"largest_held_systems"`
	StopsHoldingAt *int            `json:"stops_holding_at_systems"`
	Next           *SlimBottleneck `json:"bottleneck,omitempty"`
}

// SlimBottleneck is what gave out and why.
type SlimBottleneck struct {
	Phase  string `json:"phase"`
	Reason string `json:"reason"`
}

// SlimStep is one fleet size: whether it held, how busy the tick and sweep
// were, its systems' members, and every pipeline phase's counts in full.
type SlimStep struct {
	Systems        int             `json:"systems"`
	Held           bool            `json:"held"`
	Verdict        string          `json:"verdict"`
	Members        SlimMembers     `json:"members_per_system"`
	TickBusyShare  float64         `json:"tick_busy_share"`
	SweepBusyShare float64         `json:"sweep_busy_share"`
	KeptUp         bool            `json:"kept_up"`
	WallSeconds    float64         `json:"wall_seconds"`
	WarmupSeconds  int             `json:"warmup_seconds"`
	PipelinePhases []PipelinePhase `json:"pipeline_phases,omitempty"`
	Failed         string          `json:"failed,omitempty"`
}

// SlimMembers is the members per system without the distribution.
type SlimMembers struct {
	Systems int     `json:"systems"`
	Mean    float64 `json:"mean"`
	Min     int     `json:"min"`
	Max     int     `json:"max"`
}

// standbySettings are the Postgres settings a slim host keeps.
var standbySettings = []string{"synchronous_commit", "synchronous_standby_names"}

// slimRun is r as the file stores it, its full report kept at at.
func slimRun(r Report, at StoredReport) SlimRun {
	s := SlimRun{Date: r.Date, ReportRef: at.Ref, ReportSHA256: at.SHA256, Measurement: r.Measurement, DigestVersion: r.DigestVersion,
		Build: r.Build, Host: slimHost(r.Host),
		Settings: SlimSettings{Scenario: r.Settings.Scenario, Standard: r.Settings.Standard, ChurnRate: r.Settings.ChurnRate,
			Stream: SlimStream{FaultRate: r.Settings.Stream.FaultRate}}}
	for _, c := range r.Capacity {
		s.Capacity = append(s.Capacity, slimCapacity(c))
	}
	return s
}

// slimHost is h's fields the merge reads.
func slimHost(h Host) SlimHost {
	ps := map[string]string{}
	for _, k := range standbySettings {
		if v, ok := h.PostgresSettings[k]; ok {
			ps[k] = v
		}
	}
	return SlimHost{CPU: h.CPU, Cores: h.Cores, MemGiB: h.MemGiB, Postgres: h.Postgres, PostgresSettings: ps,
		CommitRoundTripMs: h.CommitRoundTripMs, SpeedLoopNanos: h.SpeedLoopNanos}
}

// slimCapacity is c's curve.
func slimCapacity(c CapacityResult) SlimCapacity {
	s := SlimCapacity{Candidate: c.Candidate, Replicas: c.Replicas, FallsLateAt: c.FallsLateAt, CannotKeepUpAt: c.CannotKeepUpAt,
		LargestHeld: c.LargestHeld, StopsHoldingAt: c.StopsHoldingAt}
	if c.Next != nil {
		s.Next = &SlimBottleneck{Phase: c.Next.Phase, Reason: c.Next.Reason}
	}
	for _, st := range c.Steps {
		s.Steps = append(s.Steps, slimStep(st))
	}
	return s
}

// slimStep is st's verdict, busy shares, members and pipeline phases.
func slimStep(st CapacityStep) SlimStep {
	m := st.Members
	return SlimStep{Systems: st.Systems, Held: st.Held, Verdict: st.Verdict,
		Members:       SlimMembers{Systems: m.Systems, Mean: m.Mean, Min: m.Min, Max: m.Max},
		TickBusyShare: st.TickBusyShare, SweepBusyShare: st.SweepBusyShare, KeptUp: st.KeptUp,
		WallSeconds: st.WallSeconds, WarmupSeconds: st.WarmupSeconds, PipelinePhases: st.PipelinePhases, Failed: st.Failed}
}

// checkStored refuses a standards section that does not say, for every run,
// where its full report is kept and its hash.
func checkStored(id string, runs int, stored []StoredReport) error {
	if len(stored) != runs {
		return fmt.Errorf("evalbench merge: section %s has %d runs and %d full report refs: a slim run must say where its full report is kept (-standards-ref)", id, runs, len(stored))
	}
	for i, s := range stored {
		if s.Ref == "" || s.SHA256 == "" {
			return fmt.Errorf("evalbench merge: section %s: run %d names no ref or hash for its full report (-standards-ref)", id, i)
		}
	}
	return nil
}

// slimSection is a section whose runs are stored slim; its fields are
// Section's, in the same order.
type slimSection struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Measurement    bool      `json:"measurement"`
	DigestBaseline string    `json:"digest_baseline"`
	Runs           []SlimRun `json:"runs"`
}

// MarshalJSON writes the standards section's runs slim and every other
// section as it is.
func (s Section) MarshalJSON() ([]byte, error) {
	type plain Section
	if s.stored == nil {
		return json.Marshal(plain(s))
	}
	out := slimSection{ID: s.ID, Title: s.Title, Measurement: s.Measurement, DigestBaseline: s.DigestBaseline}
	for i, r := range s.Runs {
		out.Runs = append(out.Runs, slimRun(r, s.stored[i]))
	}
	return json.Marshal(out)
}
