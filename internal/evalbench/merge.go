package evalbench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
)

// The merged report: several runs of make eval-bench (each a Report) put
// into the one file the scaling page renders (docs/src/generated/
// eval-bench.json), a section a question, every run keeping its own host
// and settings. `evalbench merge` is its generator; nothing in it is
// written by hand but the section titles and the notes below.

// The sections a merged report holds, in the page's order.
const (
	SectionSingle      = "single_replica"
	SectionDrops       = "wake_drops"
	SectionReplicas    = "two_replicas"
	SectionCorrectness = "correctness"
)

// sectionTitles are each section's heading.
var sectionTitles = map[string]string{
	SectionSingle:      "One replica",
	SectionDrops:       "Wake-ups dropped",
	SectionReplicas:    "Two replicas",
	SectionCorrectness: "Correctness",
}

// SectionOrder is the sections in the page's order.
func SectionOrder() []string {
	return []string{SectionSingle, SectionDrops, SectionReplicas, SectionCorrectness}
}

// Merged is the generated file.
type Merged struct {
	GeneratedBy string    `json:"generated_by"`
	HostClass   HostClass `json:"host_class"`
	Sections    []Section `json:"sections"`
	// Notes are the causes behind figures a reader would ask about, found by
	// reading the code and small local runs.
	Notes []Omission `json:"notes"`
}

// HostClass is the one hardware class every run in the file came from: a
// cost is exact only per class, so runs of two classes are never merged.
type HostClass struct {
	Summary  string  `json:"summary"`
	CPU      string  `json:"cpu"`
	Cores    int     `json:"cores"`
	MemGiB   float64 `json:"memory_gib"`
	Postgres string  `json:"postgres"`
	// Kind is what the host is (a VM, a laptop), as the merge was told.
	Kind string `json:"kind,omitempty"`
	// SynchronousStandby is whether the primary waited on a synchronous
	// standby (synchronous_standby_names set, synchronous_commit on), and
	// StandbyOn where it ran, as the merge was told.
	SynchronousStandby bool   `json:"synchronous_standby"`
	StandbyOn          string `json:"standby_on,omitempty"`
	// CommitRoundTripMs is the mean of the runs' single-row commit round
	// trips (each run's p50).
	CommitRoundTripMs float64 `json:"commit_round_trip_ms"`
}

// Section is one question the runs answer.
type Section struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Measurement is true when every run in it ran on the wall clock.
	Measurement bool `json:"measurement"`
	// DigestBaseline names the per-mark-serial digest the section's
	// candidates are held to: the section's own, or another wall-clock
	// section's when it ran none.
	DigestBaseline string   `json:"digest_baseline"`
	Runs           []Report `json:"runs"`
}

// SectionInput is a section's runs, as Merge reads them.
type SectionInput struct {
	ID      string
	Reports []Report
}

// Merge puts the sections' runs into one file. Every run must come from
// one host class (the CPU, cores, memory and Postgres version), else it
// refuses. kind says what the host is and standbyOn where the standby ran,
// which no run can read. Every candidate's digest check is computed afresh
// against per-mark-serial (holdBaselines), never copied from its run.
func Merge(in []SectionInput, kind, standbyOn string) (Merged, error) {
	m := Merged{GeneratedBy: "evalbench merge (cmd/evalbench)", Notes: mergeNotes()}
	var first *Report
	var rtt []float64
	sync := true
	for _, s := range in {
		title, ok := sectionTitles[s.ID]
		if !ok {
			return Merged{}, fmt.Errorf("evalbench merge: section %q: want one of %v", s.ID, SectionOrder())
		}
		if len(s.Reports) == 0 {
			return Merged{}, fmt.Errorf("evalbench merge: section %s has no run", s.ID)
		}
		sec := Section{ID: s.ID, Title: title, Measurement: true, Runs: copyReports(s.Reports)}
		for i := range sec.Runs {
			r := &sec.Runs[i]
			if first == nil {
				first = r
			} else if a, b := first.Host, r.Host; a.CPU != b.CPU || a.Cores != b.Cores || math.Round(a.MemGiB) != math.Round(b.MemGiB) || a.Postgres != b.Postgres {
				return Merged{}, fmt.Errorf("evalbench merge: section %s: a run on %s, %d cores, %.0f GiB, Postgres %s, the first on %s, %d cores, %.0f GiB, Postgres %s: one file holds one host class",
					s.ID, b.CPU, b.Cores, b.MemGiB, b.Postgres, a.CPU, a.Cores, a.MemGiB, a.Postgres)
			}
			sec.Measurement = sec.Measurement && r.Measurement
			rtt = append(rtt, r.Host.CommitRoundTripMs)
			ps := r.Host.PostgresSettings
			sync = sync && ps["synchronous_standby_names"] != "" && ps["synchronous_commit"] != "off"
		}
		m.Sections = append(m.Sections, sec)
	}
	if first == nil {
		return Merged{}, fmt.Errorf("evalbench merge: no section")
	}
	if err := holdBaselines(m.Sections); err != nil {
		return Merged{}, err
	}
	var sum float64
	for _, v := range rtt {
		sum += v
	}
	h := first.Host
	m.HostClass = HostClass{Kind: kind, CPU: h.CPU, Cores: h.Cores, MemGiB: h.MemGiB, Postgres: h.Postgres, SynchronousStandby: sync,
		CommitRoundTripMs: math.Round(sum/float64(len(rtt))*10) / 10}
	if sync {
		m.HostClass.StandbyOn = standbyOn
	}
	m.HostClass.Summary = hostSummary(m.HostClass)
	return m, nil
}

// baselineName is the candidate every digest is held to.
const baselineName = "per-mark-serial"

// copyReports copies rs and each run's candidates, so the checks Merge
// writes never reach its caller's reports.
func copyReports(rs []Report) []Report {
	out := make([]Report, len(rs))
	for i, r := range rs {
		r.Candidates = append([]Candidate(nil), r.Candidates...)
		out[i] = r
	}
	return out
}

// digestVersionOf is a run's digest version; a run from before the field
// is version 1.
func digestVersionOf(r Report) int {
	if r.DigestVersion == 0 {
		return 1
	}
	return r.DigestVersion
}

// runClock is the clock a run ran on.
func runClock(r Report) string {
	if r.Settings.Clock != "" {
		return r.Settings.Clock
	}
	if r.Measurement {
		return ClockWall
	}
	return ClockSim
}

// sideOf is candidate ci of run r as one side of a digest comparison, named
// with the section it came from when that is not the one compared in.
func sideOf(r Report, ci int, where string) digestSide {
	c := r.Candidates[ci]
	name := c.Name
	if where != "" {
		name += " (" + where + ")"
	}
	return digestSide{c: c, name: name, clock: runClock(r), margin: holdMargin(r.Settings.CalcEvery, r.Settings.SweepEvery)}
}

// baselineRef is where a section's per-mark-serial digest is.
type baselineRef struct{ sec, run, cand int }

// findBaseline is the first per-mark-serial among section si's runs; with
// wallOnly, only in a wall-clock run.
func findBaseline(secs []Section, si int, wallOnly bool) (baselineRef, bool) {
	for ri, r := range secs[si].Runs {
		if wallOnly && runClock(r) != ClockWall {
			continue
		}
		for ci, c := range r.Candidates {
			if c.Name == baselineName {
				return baselineRef{si, ri, ci}, true
			}
		}
	}
	return baselineRef{}, false
}

// holdBaselines recomputes every candidate's digest check (and whether it
// matches) against per-mark-serial's digest of the same digest version: the
// section's own when one of its runs ran it, else the first wall-clock
// section's that did, named in the section's DigestBaseline. A section
// whose runs carry two digest versions, or with no per-mark-serial digest of
// its version to be held to, is refused.
func holdBaselines(secs []Section) error {
	for si := range secs {
		sec := &secs[si]
		version := digestVersionOf(sec.Runs[0])
		for _, r := range sec.Runs[1:] {
			if v := digestVersionOf(r); v != version {
				return fmt.Errorf("evalbench merge: section %s holds digest versions %d and %d: digests of two versions are never compared", sec.ID, version, v)
			}
		}
		base, own := findBaseline(secs, si, false)
		if !own {
			found := false
			for sj := range secs {
				if sj == si {
					continue
				}
				if b, ok := findBaseline(secs, sj, true); ok && digestVersionOf(secs[sj].Runs[b.run]) == version {
					base, found = b, true
					break
				}
			}
			if !found {
				return fmt.Errorf("evalbench merge: section %s ran no %s and no wall-clock section holds a %s digest of version %d to hold it to", sec.ID, baselineName, baselineName, version)
			}
		}
		baseRun := secs[base.sec].Runs[base.run]
		where := ""
		if own {
			sec.DigestBaseline = fmt.Sprintf("%s in this section (digest version %d)", baselineName, version)
		} else {
			where = secs[base.sec].Title
			sec.DigestBaseline = fmt.Sprintf("%s of the %s section, on the same host class (digest version %d): this section ran no %s", baselineName, where, version, baselineName)
		}
		bside := sideOf(baseRun, base.cand, where)
		for ri := range sec.Runs {
			r := &sec.Runs[ri]
			for ci := range r.Candidates {
				c := &r.Candidates[ci]
				if own && ri == base.run && ci == base.cand {
					c.MatchesFirst, c.DigestCheck = nil, DigestCheck{Result: DigestBaseline}
					continue
				}
				same := c.Digest.SHA256 == bside.c.Digest.SHA256
				c.MatchesFirst = &same
				c.DigestCheck = holdDigest(bside, sideOf(*r, ci, ""))
			}
		}
	}
	return nil
}

// hostSummary is the class in one line.
func hostSummary(h HostClass) string {
	s := fmt.Sprintf("%d cores, %.0f GiB", h.Cores, h.MemGiB)
	if h.Kind != "" {
		s += " " + h.Kind
	}
	s += ", Postgres " + majorMinor(h.Postgres)
	switch {
	case h.SynchronousStandby && h.StandbyOn != "":
		s += ", a synchronous standby on " + h.StandbyOn
	case h.SynchronousStandby:
		s += ", a synchronous standby"
	default:
		s += ", no synchronous standby"
	}
	return s + fmt.Sprintf(", commit round trip %.1f ms", h.CommitRoundTripMs)
}

// majorMinor is a server version's leading number ("18.7" of "18.7 (Debian
// 18.7-1.pgdg13+5)").
func majorMinor(v string) string {
	for i, r := range v {
		if r == ' ' {
			return v[:i]
		}
	}
	return v
}

// ReadReport reads one run's report.
func ReadReport(path string) (Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		return Report{}, fmt.Errorf("evalbench merge: %s: %w", path, err)
	}
	return r, nil
}

// WriteMerged writes m to path, indented, with a trailing newline.
func WriteMerged(path string, m Merged) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// mergeNotes are the causes behind the figures a reader would ask about.
func mergeNotes() []Omission {
	return []Omission{
		{"A calc outcome's p50 is one tick or none", "ingest lands each second's samples on the second, and every calc tick fires on the same second, so a landing's calc marks are served by the tick that fires with it only when that tick claims them after the landing commits, and otherwise by the next one: a calc outcome takes tens of milliseconds or about a second, and little between. Where the two are near even, the p50 falls between them and moves far on a small change in how long a tick works before it claims. That is why wake-carried's calc p50 was about 600 ms with no wake-up lost and about 80 ms with one in ten lost: its tick claims sooner than any other candidate's when it has no due mark to read from Postgres, before most landings commit (about 40 ms with the synchronous standby), and a lost wake-up gives it marks to read first. Local runs at 1,000 systems put about half of the calc outcomes past 500 ms for owner-map, due-marks and wake-carried alike, and delaying each landing by 20 ms put most of them there for all three. The p99, about a second for every set-based candidate, is the figure the tick sets"},
		{"Calc outcomes on two replicas", "the same split: each replica's tick holds half the keys and often has nothing to serve, so it claims sooner (a local tick's p50 fell from 21 ms on one replica to 4 ms on two) and more landings commit after it; past half, the p50 moves to the next tick. No claim waited on the other replica (each claims with skip locked and the runs fell no more than about a second behind), and which replica lands a batch does not decide which serves its marks"},
		{"Component event outcomes near a second", "the set-based candidates evaluate component event rules on the calc tick, which reads the marks before the landing that fires with it commits, so the outcome comes on the next tick; per-mark-serial evaluates them in the landing's own transaction, which times as zero"},
		{"The correctness run's first candidate", "the simulated-clock run ran before the clock waited for each second's work: per-mark-serial fell minutes behind, its clock jumped to the wall to catch up, and it left system event outcomes unresolved and a digest of its own, so every other candidate's comparison reads void; the other eight digests equal the wall-clock runs', which per-mark-serial also leaves on the wall clock"},
	}
}
