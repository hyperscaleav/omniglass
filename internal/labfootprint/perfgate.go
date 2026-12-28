package labfootprint

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/lab"
)

// The perf gate (#1640, amending ADR-0094): a whole scale lab measured end
// to end and compared with a committed baseline generated on a known host.
// Every figure falls in one of five classes. The exact class must read 0 on
// every run, whatever the baseline holds. The ceiling class must stay at or
// under a stated ceiling on every run, on any host: a headroom the platform
// keeps, not a cost compared with a baseline (#1896). The host-independent class (counts
// and bytes a system costs) gates on any host. The host-dependent class
// (time and resources) gates only on the host the baseline was generated on,
// and is reported everywhere else. The reported class is shown beside them and
// never gates: it says where a rise came from (#4155). A gated figure is the
// median of the runs, and fails only when it is past its tolerance and past the
// noise the runs themselves show. The tables below are the gate: changing a tolerance is a
// reviewed code change, never an edit to a baseline file.

// ConsumerLaneBusyCeiling is the highest share of a window the busiest ingest
// lane may spend landing batches (#1896). Under it a lane lands at least 1.4
// times what arrives; the 3,000 soak's single lane ran at 85 % and saturated
// when a batch grew about 18 % costlier. Measured on 2026-12-03: the 1,000
// rung's busiest lane read 0.41 on the gate's host class, and the 3,000 lab's
// read 0.27 to 0.54 in 5-minute windows (the 7-day soak's at most 0.52), so the
// ceiling sits clear of a healthy run's window-to-window spread.
const ConsumerLaneBusyCeiling = 0.7

// LatencyFloorMS is the least a p95 latency figure may move, or spread across
// runs, before the gate counts it (#3142). A tolerance that is only a share of
// the median is too fine to measure on a tiny figure: 20 % of a 0.05 ms p95 is
// 0.01 ms, and runs of the same build were seen 0.012 ms apart, which is timer
// and scheduler noise. Above a 0.1 ms median the 20 % share is the wider of the
// two, so the floor changes nothing there.
const LatencyFloorMS = 0.02

// MinPollRuns is the fewest poll runs of a protocol every run must hold for
// its p95 to gate. A p95 is set by the slowest 5 % of the runs, so 400 puts at
// least 20 polls there. With a few, one slow poll moves the figure: a 300
// system baseline was refused on websocket, the protocol polled least (#4155).
const MinPollRuns = 400

// PerfClass is how a figure gates.
type PerfClass string

const (
	// ClassExact must read 0 on every run.
	ClassExact PerfClass = "exact"
	// ClassHostIndependent gates against the baseline on any host.
	ClassHostIndependent PerfClass = "host-independent"
	// ClassHostDependent gates only on the baseline's host.
	ClassHostDependent PerfClass = "host-dependent"
	// ClassCeiling must stay at or under a stated ceiling on every run.
	ClassCeiling PerfClass = "ceiling"
	// ClassReported is shown beside its baseline and never gates.
	ClassReported PerfClass = "reported"
)

// PerfStatus is how a figure, or a whole check, reads.
type PerfStatus string

const (
	PerfPass PerfStatus = "pass"
	PerfFail PerfStatus = "fail"
	// PerfNoisy is a figure whose fresh runs spread past its tolerance: the
	// check could not have seen a regression of that size. It does not fail.
	PerfNoisy PerfStatus = "noisy"
	// PerfReported is a figure shown but not gated: host-dependent on
	// another host, or one the baseline does not hold.
	PerfReported PerfStatus = "reported"
	// PerfImproved is a figure better than its tolerance: refresh the
	// baseline.
	PerfImproved PerfStatus = "improved"
	// PerfInvalid is a check whose runs were not clean, or not the
	// baseline's fleet: no figure was compared.
	PerfInvalid PerfStatus = "invalid"
)

// Fingerprint is the host a lab ran on. Two hosts are the same machine when
// the CPU model, the logical cores and the memory match; the Go version and
// the build are recorded, not matched, since a change to either is what a
// check is for.
type Fingerprint struct {
	CPU       string `json:"cpu"`
	Cores     int    `json:"cores"`
	MemoryGiB int    `json:"memory_gib"`
	Go        string `json:"go"`
	// Build is the image the baseline's runs measured; a run's own build is
	// on its report.
	Build string `json:"build,omitempty"`
}

// SameMachine reports whether f and o are the same class of machine.
func (f Fingerprint) SameMachine(o Fingerprint) bool {
	return f.CPU != "" && f.CPU == o.CPU && f.Cores == o.Cores && f.MemoryGiB == o.MemoryGiB
}

func (f Fingerprint) String() string {
	return fmt.Sprintf("%s, %d cores, %d GiB", f.CPU, f.Cores, f.MemoryGiB)
}

// PerfInputs are what a baseline's runs were measured with; a check measures
// with the same.
type PerfInputs struct {
	Size       string `json:"size"`
	Scenario   string `json:"scenario"`
	Systems    int    `json:"systems"`
	WarmupS    int    `json:"warmup_seconds"`
	WindowS    int    `json:"window_seconds"`
	FleetReads int    `json:"fleet_reads"`
	// PlanDigest is the device set the scenario at its size placed.
	PlanDigest string `json:"plan_digest"`
	// SimClock is the UTC time of day the runs' simulated clock was pinned to
	// at bring-up (#2874); empty on a baseline from before the pin, whose runs
	// were on real time.
	SimClock string `json:"sim_clock,omitempty"`
}

// PerfInputsOf is the inputs a size measures with, with its plan's digest.
func PerfInputsOf(s lab.PerfSize) (PerfInputs, error) {
	digest, err := lab.PerfPlanDigest(s.Scenario, s.Systems)
	if err != nil {
		return PerfInputs{}, err
	}
	return PerfInputs{Size: s.Name, Scenario: s.Scenario, Systems: s.Systems,
		WarmupS: int(s.Warmup.Seconds()), WindowS: int(s.Window.Seconds()),
		FleetReads: s.FleetReads, PlanDigest: digest, SimClock: lab.PerfSimClock}, nil
}

// BaselineFigure is one gated figure over the baseline's runs.
type BaselineFigure struct {
	Name   string    `json:"name"`
	Median float64   `json:"median"`
	Spread float64   `json:"spread"`
	Values []float64 `json:"values"`
}

// Baseline is a committed baseline file: generated by `lab perf baseline`,
// never written by hand.
type Baseline struct {
	Inputs  PerfInputs       `json:"inputs"`
	Host    Fingerprint      `json:"host"`
	Runs    int              `json:"runs"`
	Figures []BaselineFigure `json:"figures"`
}

// Write writes the baseline as indented JSON.
func (b Baseline) Write(w io.Writer) error {
	out, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(out, '\n'))
	return err
}

// ReadBaseline reads a baseline file, refusing one that names a field the
// gate does not know or holds no figure.
func ReadBaseline(r io.Reader) (Baseline, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var b Baseline
	if err := dec.Decode(&b); err != nil {
		return Baseline{}, fmt.Errorf("read baseline: %w", err)
	}
	if b.Inputs.Scenario == "" || len(b.Figures) == 0 {
		return Baseline{}, errors.New("read baseline: it names no scenario or holds no figure")
	}
	return b, nil
}

// Tolerances overrides the table's tolerance for a figure family, as a
// fraction of the baseline's median. Nil is the table's.
type Tolerances map[string]float64

// gatedFamily is a figure family the gate compares with the baseline. Read
// returns each figure the family has in a report, by name; a figure the
// report did not measure is absent.
type gatedFamily struct {
	Family    string
	Class     PerfClass
	Tolerance float64
	// Floor is the least the tolerance allows, in the figure's own unit,
	// whatever share of the baseline Tolerance comes to. 0 is no floor.
	Floor float64
	// TwoSided figures fail past the tolerance either way: a rate that falls
	// is a change in what the lab does, not an improvement.
	TwoSided bool
	Unit     string
	About    string
	Read     func(ScaleReport) map[string]float64
	// MinRuns is the fewest poll runs behind a figure, in every run, for it
	// to gate; Runs reads a run's count by figure name. 0 is no minimum.
	MinRuns int
	Runs    func(ScaleReport) map[string]int
}

// fewestRuns is the smallest count of poll runs behind name in any run, 0 for
// a run that polled none.
func (fam gatedFamily) fewestRuns(name string, runs []ScaleReport) int {
	fewest := 0
	for i, r := range runs {
		if n := fam.Runs(r)[name]; i == 0 || n < fewest {
			fewest = n
		}
	}
	return fewest
}

func tooFewNote(fewest, need int) string {
	return fmt.Sprintf("too few to gate: %d poll runs in its smallest run, needs %d", fewest, need)
}

// TooFewPollRuns names each figure the runs hold too few poll runs to gate,
// with how many it had: what a baseline made from them leaves out.
func TooFewPollRuns(runs []ScaleReport) []string {
	var out []string
	for _, fam := range gatedFamilies() {
		if fam.MinRuns == 0 {
			continue
		}
		names, _ := gatedValues(fam, runs)
		for _, n := range names {
			if fewest := fam.fewestRuns(n, runs); fewest < fam.MinRuns {
				out = append(out, n+": "+tooFewNote(fewest, fam.MinRuns))
			}
		}
	}
	return out
}

// exactFamily is a figure family that must read 0 on every run.
type exactFamily struct {
	Family string
	About  string
	Read   func(ScaleReport) []exactReading
}

// exactReading is one exact figure in one run. Missing is a figure the run
// could not measure, which fails like a nonzero one.
type exactReading struct {
	Name    string
	Value   float64
	Missing bool
	Note    string
}

func one(name string, v float64) map[string]float64 { return map[string]float64{name: v} }

// perSystem is a figure divided by the run's systems, absent when the run
// counted none.
func perSystem(name string, v float64, r ScaleReport) map[string]float64 {
	if r.Systems <= 0 {
		return nil
	}
	return one(name, v/float64(r.Systems))
}

func positive(name string, v float64) map[string]float64 {
	if v <= 0 {
		return nil
	}
	return one(name, v)
}

func serverContainer(r ScaleReport) (ScaleContainer, bool) {
	for _, c := range r.Containers {
		if c.Name == "server" {
			return c, true
		}
	}
	return ScaleContainer{}, false
}

// gatedFamilies is the gate's compared figures, in the order the verdict
// lists them.
func gatedFamilies() []gatedFamily {
	return []gatedFamily{
		{Family: "metric_rows_per_minute_per_system", Class: ClassHostIndependent, Tolerance: 0.02, TwoSided: true, Unit: "rows/min",
			About: "metric rows the fleet writes a minute, per system",
			Read: func(r ScaleReport) map[string]float64 {
				return perSystem("metric_rows_per_minute_per_system", r.MetricRowsPerMinute, r)
			}},
		{Family: "property_rows_per_minute_per_system", Class: ClassHostIndependent, Tolerance: 0.25, TwoSided: true, Unit: "rows/min",
			About: "property rows the fleet writes a minute, per system; a window holds about 90 at ci's size, so count noise sets its tolerance",
			Read: func(r ScaleReport) map[string]float64 {
				return perSystem("property_rows_per_minute_per_system", r.PropertyRowsPerMinute, r)
			}},
		{Family: "database_bytes_per_day_per_system", Class: ClassHostIndependent, Tolerance: 0.15, Unit: "bytes/day",
			About: "the database's growth a day, per system; storage grows in allocation steps a 5 minute window does not average out, so its tolerance is wider",
			Read: func(r ScaleReport) map[string]float64 {
				return perSystem("database_bytes_per_day_per_system", r.DatabaseBytesPerDay, r)
			}},
		{Family: "wal_bytes_per_sample", Class: ClassHostIndependent, Tolerance: 0.10, Unit: "bytes",
			About: "WAL written per landed sample; moves with checkpoint timing, so its tolerance is wider",
			Read:  func(r ScaleReport) map[string]float64 { return positive("wal_bytes_per_sample", r.WALBytesPerSample) }},
		{Family: "samples_per_batch", Class: ClassHostIndependent, Tolerance: 0.05, TwoSided: true, Unit: "samples",
			About: "samples a landed batch carries",
			Read:  func(r ScaleReport) map[string]float64 { return positive("samples_per_batch", r.SamplesPerBatch) }},
		unitCostFamily("unit_cost_statements_per_evaluation", ClassHostIndependent, 0.10, "statements",
			"database statements one evaluation of a rule kind issues, claim overhead included (the capacity model's unit costs, #3281)"),
		unitCostFamily("unit_cost_wal_bytes_per_evaluation", ClassHostIndependent, 0.10, "bytes",
			"WAL one evaluation of a rule kind writes, claim overhead included; moves with checkpoint timing, so its tolerance is wider than a count's"),
		unitCostFamily("unit_cost_db_ms_per_evaluation", ClassHostDependent, 0.20, "ms",
			"database time one evaluation of a rule kind takes, claim overhead included"),
		pollRunFamily(),
		endpointFamily("simulator_answer_p95_ms", ClassReported, 0, 0,
			"the simulator's own p95 time to answer a request, per protocol; not Omniglass's time",
			func(p closedloop.EndpointProtocol) closedloop.Quantiles { return p.SimulatorAnswer }),
		{Family: "ingest_lag_p95_ms", Class: ClassHostDependent, Tolerance: 0.20, Floor: LatencyFloorMS, Unit: "ms",
			About: "p95 from a sample's probe to its commit",
			Read: func(r ScaleReport) map[string]float64 {
				if r.IngestLagGap != nil || r.IngestLag.N == 0 {
					return nil
				}
				return one("ingest_lag_p95_ms", r.IngestLag.P95)
			}},
		{Family: "server_millicores", Class: ClassHostDependent, Tolerance: 0.15, Unit: "millicores",
			About: "the server container's CPU over the window",
			Read: func(r ScaleReport) map[string]float64 {
				if c, ok := serverContainer(r); ok {
					return one("server_millicores", c.Millicores)
				}
				return nil
			}},
		{Family: "server_working_set_mib", Class: ClassHostDependent, Tolerance: 0.15, Unit: "MiB",
			About: "the median of the server container's working set read across the window",
			Read: func(r ScaleReport) map[string]float64 {
				if c, ok := serverContainer(r); ok {
					return one("server_working_set_mib", c.WorkingSetMiB)
				}
				return nil
			}},
		{Family: "fleet_view_p95_ms", Class: ClassHostDependent, Tolerance: 0.20, Floor: LatencyFloorMS, Unit: "ms",
			About: "p95 of the console's fleet view reads across the window",
			Read: func(r ScaleReport) map[string]float64 {
				if r.FleetView.N == 0 {
					return nil
				}
				return one("fleet_view_p95_ms", r.FleetView.P95)
			}},
	}
}

// endpointFamily is one of the closed loop's times, one figure per protocol.
func endpointFamily(family string, class PerfClass, tol, floor float64, about string,
	of func(closedloop.EndpointProtocol) closedloop.Quantiles) gatedFamily {
	return gatedFamily{Family: family, Class: class, Tolerance: tol, Floor: floor, Unit: "ms", About: about,
		Read: func(r ScaleReport) map[string]float64 {
			if r.Endpoints == nil {
				return nil
			}
			out := map[string]float64{}
			for _, p := range r.Endpoints.Protocols {
				if q := of(p); q.N > 0 || q.P95 > 0 {
					out[family+"/"+p.Protocol] = q.P95
				}
			}
			return out
		}}
}

// pollRunFamily is the gated poll time: a protocol's figure gates only when
// every run held MinPollRuns runs of it.
func pollRunFamily() gatedFamily {
	const name = "poll_run_p95_ms"
	of := func(p closedloop.EndpointProtocol) closedloop.Quantiles { return p.PollRun }
	fam := endpointFamily(name, ClassHostDependent, 0.20, LatencyFloorMS, fmt.Sprintf(
		"p95 time of the outposts' poll runs, start to end, per protocol; gates only when every run has at least %d poll runs of it", MinPollRuns), of)
	fam.MinRuns = MinPollRuns
	fam.Runs = func(r ScaleReport) map[string]int {
		out := map[string]int{}
		if r.Endpoints != nil {
			for _, p := range r.Endpoints.Protocols {
				out[name+"/"+p.Protocol] = of(p).N
			}
		}
		return out
	}
	return fam
}

// unitCostFamily is a unit-cost figure family: the run's UnitCosts under the
// family's name, one figure per rule kind. A figure the run did not read is
// absent, and one the baseline does not hold reads reported until a lab run
// fills the baseline.
func unitCostFamily(family string, class PerfClass, tol float64, unit, about string) gatedFamily {
	return gatedFamily{Family: family, Class: class, Tolerance: tol, Unit: unit, About: about,
		Read: func(r ScaleReport) map[string]float64 {
			out := map[string]float64{}
			for name, v := range r.UnitCosts {
				if strings.HasPrefix(name, family+"/") && v > 0 {
					out[name] = v
				}
			}
			return out
		}}
}

// exactFamilies is the figures that must read 0, in the order the verdict
// lists them.
func exactFamilies() []exactFamily {
	return []exactFamily{
		{Family: "closed_loop_loss", About: "every closed-loop gap from endpoint to database (#1639), per gap",
			Read: func(r ScaleReport) []exactReading {
				var out []exactReading
				for _, g := range closedloop.GapNames() {
					name := "closed_loop_loss/" + g
					if r.Endpoints == nil {
						out = append(out, exactReading{Name: name, Missing: true, Note: "not measured: " + cmpOr(r.EndpointsGap, "the closed loop was not read")})
						continue
					}
					i := slices.IndexFunc(r.Endpoints.GapTotals, func(t closedloop.GapTotal) bool { return t.Gap == g })
					if i < 0 {
						out = append(out, exactReading{Name: name, Missing: true, Note: "not measured: no total for the gap"})
						continue
					}
					out = append(out, exactReading{Name: name, Value: float64(r.Endpoints.GapTotals[i].Loss)})
				}
				return out
			}},
		{Family: "ingest_lag_not_measured", About: "1 when no sample probed in the window had landed by its end",
			Read: func(r ScaleReport) []exactReading {
				if r.IngestLagGap != nil {
					return []exactReading{{Name: "ingest_lag_not_measured", Value: 1, Note: r.IngestLagGap.Reason}}
				}
				return []exactReading{{Name: "ingest_lag_not_measured"}}
			}},
		{Family: "redeliveries", About: "telemetry batches the server logged as redelivered or abandoned",
			Read: func(r ScaleReport) []exactReading {
				return []exactReading{{Name: "redeliveries", Value: float64(r.Redeliveries.Total())}}
			}},
		{Family: "delivery_loss", About: "each telemetry kind's loss across each hop (#1641), per hop and kind",
			Read: func(r ScaleReport) []exactReading {
				if r.DeliveryNotRead != "" {
					return []exactReading{{Name: "delivery_loss", Missing: true, Note: "not measured: " + r.DeliveryNotRead}}
				}
				var out []exactReading
				for _, d := range r.Delivery {
					if d.Loss != nil {
						out = append(out, exactReading{Name: deliveryFigure(d), Value: *d.Loss, Note: lossNote(d)})
					}
				}
				// A read with no kind to account is not a 0: a fleet that
				// delivered nothing in the window lost everything it sent.
				if len(out) == 0 {
					return []exactReading{{Name: "delivery_loss", Missing: true, Note: "not measured: no telemetry kind carried items in the window"}}
				}
				return out
			}},
		{Family: "worklist_loss", About: "each outpost's worst share of worklist pulls refused or unreadable (#1868), per outpost",
			Read: func(r ScaleReport) []exactReading {
				if gap := r.worklistGap(); gap != "" {
					return []exactReading{{Name: "worklist_loss", Missing: true, Note: "not measured: " + gap}}
				}
				var out []exactReading
				for _, n := range slices.Sorted(maps.Keys(r.WorklistLoss)) {
					x := exactReading{Name: "worklist_loss/" + n, Value: r.WorklistLoss[n]}
					if x.Value > 0 {
						x.Note = fmt.Sprintf("%.0f%% of %s's worklist pulls failed, refused or unreadable, in its worst window", 100*x.Value, n)
					}
					out = append(out, x)
				}
				// An outpost that reported nothing fails its reading: every
				// running outpost reports the ratio every window.
				for _, n := range r.WorklistUnreported {
					out = append(out, exactReading{Name: "worklist_loss/" + n, Missing: true,
						Note: n + " reported no worklist pull loss in the window"})
				}
				slices.SortFunc(out, func(a, b exactReading) int { return strings.Compare(a.Name, b.Name) })
				return out
			}},
		{Family: "ingest_backlog_growth", About: "the telemetry requests the server answered busy, per report, when the count rose at every report from the window's start by more than ten seconds of the fleet's batches (#1896, #3302): ingest behind its arrivals",
			Read: func(r ScaleReport) []exactReading {
				t := r.IngestBacklog
				if !t.Measured {
					// A report from a build before the figure carries no
					// reading and no reason.
					return []exactReading{{Name: "ingest_backlog_growth", Missing: true, Note: "not measured: " + cmpOr(t.Reason, "the run carries no backlog reading (a build before #1896 recorded none): measure it again")}}
				}
				x := exactReading{Name: "ingest_backlog_growth", Value: t.Growth}
				if t.Growth > 0 {
					x.Note = fmt.Sprintf("the server's busy replies rose at each of %d reports, from %s to %s: the landing pool is behind its arrivals, and the outposts hold the rest in their spools", t.Reads, count(t.First), count(t.Last))
				}
				return []exactReading{x}
			}},
		{Family: "delivery_unsettled_boots", About: "outpost boots whose batches had not all settled when the read ran out",
			Read: func(r ScaleReport) []exactReading {
				return []exactReading{{Name: "delivery_unsettled_boots", Value: float64(len(r.DeliveryUnsettled)), Note: unsettledNote(r)}}
			}},
	}
}

// ceilingFamily is a figure family that must stay at or under a stated
// ceiling on every run, on any host and whatever the baseline holds. Read
// returns the run's value, or ok false with why it was not measured.
type ceilingFamily struct {
	Family  string
	Ceiling float64
	Unit    string
	About   string
	Read    func(ScaleReport) (value float64, note string, ok bool)
}

// ceilingFamilies is the figures gated against a ceiling, in the order the
// verdict lists them.
func ceilingFamilies() []ceilingFamily {
	return []ceilingFamily{
		{Family: "consumer_lane_busy", Ceiling: ConsumerLaneBusyCeiling, Unit: "share",
			About: "the busiest ingest lane's share of the window spent landing batches (#1896); past the ceiling a lane lands less than 1.4 times what arrives",
			Read: func(r ScaleReport) (float64, string, bool) {
				l := r.ConsumerLane
				if !l.Measured {
					return 0, "not measured: " + cmpOr(l.Reason, "the lane tallies were not read"), false
				}
				if l.Busiest == "" {
					return l.BusyFraction, "the one lane", true
				}
				return l.BusyFraction, fmt.Sprintf("lane %s, the busiest of %d", l.Busiest, l.Lanes), true
			}},
	}
}

// ceilingVerdicts reads every ceiling figure on every run: the worst run is
// the figure, and past the ceiling, or not measured in any run, fails.
func ceilingVerdicts(runs []ScaleReport) []FigureVerdict {
	var out []FigureVerdict
	for _, fam := range ceilingFamilies() {
		f := FigureVerdict{Name: fam.Family, Family: fam.Family, Class: ClassCeiling, Status: PerfPass, Tolerance: fam.Ceiling}
		missing, read := false, false
		for _, r := range runs {
			v, note, ok := fam.Read(r)
			switch {
			case !ok:
				// A run that could not be read says why, over any value.
				missing, f.Note = true, note
			case !read || v > f.Observed:
				f.Observed, read = v, true
				if !missing {
					f.Note = note
				}
			}
		}
		if missing || f.Observed > fam.Ceiling {
			f.Status = PerfFail
		}
		f.Delta = f.Observed - fam.Ceiling
		out = append(out, f)
	}
	return out
}

// deliverySubject is what a delivery row counts: its kind, or on the sim hop,
// whose rows are one a protocol with no kind (#1694), its protocol, or on the
// publish hop, whose one row counts calls (#1746), pushes.
func deliverySubject(d DeliveryRow) string {
	switch d.Hop {
	case delivery.Sim:
		return d.Protocol
	case delivery.Publish:
		return "pushes"
	}
	return string(d.Kind)
}

// deliveryFigure is a delivery row's exact figure name,
// delivery_loss/<hop>/<kind>, the sim hop's naming its protocol in place of
// the kind. A push-lane or server-lane row (#1696, #3513) names its lane first, so it is never
// folded into the outpost lane's row for the same hop and kind.
func deliveryFigure(d DeliveryRow) string {
	if d.Lane == LanePush || d.Lane == LaneServer {
		return fmt.Sprintf("delivery_loss/%s/%s/%s", d.Lane, d.Hop, deliverySubject(d))
	}
	return fmt.Sprintf("delivery_loss/%s/%s", d.Hop, deliverySubject(d))
}

// lossNote names a lossy delivery row's kind (or protocol), hop and cause,
// with its lane when it is the push lane's, empty when the row lost nothing.
func lossNote(d DeliveryRow) string {
	if d.Lost() == 0 {
		return ""
	}
	at := string(d.Hop)
	if d.Lane == LanePush || d.Lane == LaneServer {
		at += " on the " + string(d.Lane) + " lane"
	}
	return fmt.Sprintf("%s lost %d of %d at %s, cause %s", deliverySubject(d), d.Lost(), d.In, at, cmpOr(string(d.Cause()), "unknown"))
}

// unsettledNamed is how many unsettled boots a note names before it counts
// the rest.
const unsettledNamed = 3

// unsettledNote names the run's unsettled boots, the first few by outpost and
// boot, with the read's own note on why, empty when every boot settled.
func unsettledNote(r ScaleReport) string {
	if len(r.DeliveryUnsettled) == 0 {
		return ""
	}
	var named []string
	for _, u := range r.DeliveryUnsettled[:min(len(r.DeliveryUnsettled), unsettledNamed)] {
		named = append(named, fmt.Sprintf("outpost %s boot %s", u.Outpost, u.Boot))
	}
	note := "no ratio read from " + strings.Join(named, ", ")
	if more := len(r.DeliveryUnsettled) - unsettledNamed; more > 0 {
		note += fmt.Sprintf(" and %d more", more)
	}
	if r.DeliveryNote != "" {
		note += "; " + r.DeliveryNote
	}
	return note
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// FigureVerdict is one figure's comparison. Observed is the runs' median
// (the worst run, for an exact figure); Delta is Observed less Baseline, and
// DeltaRatio that over the baseline.
type FigureVerdict struct {
	Name           string     `json:"name"`
	Family         string     `json:"family"`
	Class          PerfClass  `json:"class"`
	Status         PerfStatus `json:"status"`
	Baseline       float64    `json:"baseline"`
	Observed       float64    `json:"observed"`
	Delta          float64    `json:"delta"`
	DeltaRatio     float64    `json:"delta_ratio"`
	BaselineSpread float64    `json:"baseline_spread"`
	Spread         float64    `json:"spread"`
	Tolerance      float64    `json:"tolerance"`
	// Floor is the figure's least allowed move in its own unit, 0 when it
	// has none.
	Floor float64 `json:"floor,omitempty"`
	// PollRuns is the poll runs behind the figure in its smallest run, for a
	// figure that needs a number of them to gate.
	PollRuns *int   `json:"poll_runs,omitempty"`
	Note     string `json:"note,omitempty"`
}

// PerfVerdict is a check: invalid, fail, noisy or pass, with every figure.
type PerfVerdict struct {
	Status       PerfStatus      `json:"status"`
	Size         string          `json:"size"`
	Runs         int             `json:"runs"`
	Invalid      []string        `json:"invalid,omitempty"`
	BaselineHost Fingerprint     `json:"baseline_host"`
	Host         *Fingerprint    `json:"host,omitempty"`
	HostMatch    bool            `json:"host_match"`
	Figures      []FigureVerdict `json:"figures,omitempty"`
}

// Failed is whether the check exits nonzero: on a fail or an invalid run.
// A noisy check does not fail.
func (v PerfVerdict) Failed() bool { return v.Status == PerfFail || v.Status == PerfInvalid }

// ComparePerf compares fresh runs with a baseline. It refuses runs that are
// not clean or not the baseline's fleet before any figure is compared.
func ComparePerf(base Baseline, runs []ScaleReport, tol Tolerances) PerfVerdict {
	v := PerfVerdict{Size: base.Inputs.Size, Runs: len(runs), BaselineHost: base.Host}
	if reasons := invalidRuns(base.Inputs, runs); len(reasons) > 0 {
		v.Status, v.Invalid = PerfInvalid, reasons
		return v
	}
	host, one := runsHost(runs)
	v.Host = host
	v.HostMatch = one && host != nil && base.Host.SameMachine(*host)
	v.Figures = append(append(exactVerdicts(runs), ceilingVerdicts(runs)...), gatedVerdicts(base, runs, tol, v.HostMatch)...)
	slices.SortStableFunc(v.Figures, func(a, b FigureVerdict) int { return statusRank(a.Status) - statusRank(b.Status) })
	v.Status = PerfPass
	for _, f := range v.Figures {
		switch {
		case f.Status == PerfFail:
			v.Status = PerfFail
		case f.Status == PerfNoisy && v.Status == PerfPass:
			v.Status = PerfNoisy
		}
	}
	return v
}

// statusRank orders the verdict's rows: failed first, then noisy, then the
// rest in table order.
func statusRank(s PerfStatus) int {
	switch s {
	case PerfFail:
		return 0
	case PerfNoisy:
		return 1
	}
	return 2
}

// pinName is a pin as a reader sees it: the time of day, or real time.
func pinName(simClock string) string {
	if simClock == "" {
		return "real time"
	}
	return simClock
}

// invalidRuns is why the runs cannot be compared with a baseline measured
// with in, each reason once with the runs it holds for.
func invalidRuns(in PerfInputs, runs []ScaleReport) []string {
	if len(runs) == 0 {
		return []string{"no runs to compare"}
	}
	// The device set is checked on both sides: a baseline or a run that
	// names none cannot be said to measure the other's fleet.
	if in.PlanDigest == "" {
		return []string{"the baseline names no device set: regenerate it with lab perf baseline"}
	}
	var order []string
	byReason := map[string][]string{}
	add := func(i int, reason string) {
		if _, ok := byReason[reason]; !ok {
			order = append(order, reason)
		}
		byReason[reason] = append(byReason[reason], strconv.Itoa(i+1))
	}
	window := func(s int) string { return (time.Duration(s) * time.Second).String() }
	for i, r := range runs {
		if r.Scenario != in.Scenario || r.Systems != in.Systems {
			add(i, fmt.Sprintf("the run measured %s at %d systems; the baseline is %s at %d", r.Scenario, r.Systems, in.Scenario, in.Systems))
		}
		if r.WindowS != in.WindowS || r.WarmupS != in.WarmupS {
			add(i, fmt.Sprintf("the run measured a %s window after %s; the baseline a %s window after %s",
				window(r.WindowS), window(r.WarmupS), window(in.WindowS), window(in.WarmupS)))
		}
		switch {
		case r.PlanDigest == "":
			add(i, "the run recorded no device set (a series from before the gate, or a scenario this build could not plan)")
		case r.PlanDigest != in.PlanDigest:
			add(i, "this build places a different device set than the baseline's: regenerate the baseline")
		}
		if r.SimClock == "" && in.SimClock != "" {
			add(i, fmt.Sprintf("the run's lab was not brought up by the gate (a sampling series, or one from before the pin), so its clock is not known to be pinned to the baseline's %s: measure fresh labs with lab perf check", in.SimClock))
		} else if r.SimClock != in.SimClock {
			add(i, fmt.Sprintf("the run's simulated clock was pinned to %s; the baseline's to %s: the lab day's hour moves the property rows, so regenerate the baseline or check with its pin",
				pinName(r.SimClock), pinName(in.SimClock)))
		}
		if r.Endpoints == nil {
			continue
		}
		for _, n := range r.Endpoints.Outposts {
			if n.Restarted {
				add(i, fmt.Sprintf("outpost %s restarted or changed fleet during the window", n.Outpost))
			}
			if n.Impaired {
				add(i, fmt.Sprintf("outpost %s carried an impairment: a gated lab is never impaired, so a fault was left on", n.Outpost))
			}
		}
		for _, g := range r.Endpoints.GapTotals {
			if g.Impaired > 0 {
				add(i, fmt.Sprintf("gap %s read %d impaired: a gated lab is never impaired, so a fault was left on", g.Gap, g.Impaired))
			}
		}
	}
	out := make([]string, len(order))
	for i, reason := range order {
		runs := byReason[reason]
		label := "run"
		if len(runs) > 1 {
			label = "runs"
		}
		out[i] = fmt.Sprintf("%s (%s %s)", reason, label, strings.Join(runs, ", "))
	}
	return out
}

// runsHost is the runs' host, and whether every run ran on that one machine.
func runsHost(runs []ScaleReport) (*Fingerprint, bool) {
	if len(runs) == 0 || runs[0].Host == nil {
		return nil, false
	}
	for _, r := range runs[1:] {
		if r.Host == nil || !r.Host.SameMachine(*runs[0].Host) {
			return runs[0].Host, false
		}
	}
	return runs[0].Host, true
}

// exactVerdicts reads every exact figure on every run: the worst run is the
// figure, and anything but 0 fails.
func exactVerdicts(runs []ScaleReport) []FigureVerdict {
	var out []FigureVerdict
	for _, fam := range exactFamilies() {
		var names []string
		worst := map[string]*FigureVerdict{}
		missing := map[string]int{}
		for _, r := range runs {
			for _, x := range fam.Read(r) {
				f, ok := worst[x.Name]
				if !ok {
					names = append(names, x.Name)
					f = &FigureVerdict{Name: x.Name, Family: fam.Family, Class: ClassExact, Status: PerfPass}
					worst[x.Name] = f
				}
				switch {
				case x.Missing:
					missing[x.Name]++
					f.Note = x.Note
				case x.Value > f.Observed:
					// The worst run says why, unless a run that could not
					// be read already has.
					f.Observed = x.Value
					if missing[x.Name] == 0 {
						f.Note = x.Note
					}
				}
			}
		}
		for _, n := range names {
			f := worst[n]
			if missing[n] > 0 || f.Observed != 0 {
				f.Status = PerfFail
			}
			f.Delta = f.Observed
			out = append(out, *f)
		}
	}
	return out
}

func toleranceOf(fam gatedFamily, tol Tolerances) float64 {
	if t, ok := tol[fam.Family]; ok {
		return t
	}
	return fam.Tolerance
}

// gatedValues is each run's value of each figure of the family, by name, in
// the order names first appear; a run that did not measure a name has no
// value for it.
func gatedValues(fam gatedFamily, runs []ScaleReport) ([]string, map[string][]float64) {
	var names []string
	vals := map[string][]float64{}
	for _, r := range runs {
		got := fam.Read(r)
		keys := make([]string, 0, len(got))
		for k := range got {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if _, ok := vals[k]; !ok {
				names = append(names, k)
			}
			vals[k] = append(vals[k], got[k])
		}
	}
	return names, vals
}

func gatedVerdicts(base Baseline, runs []ScaleReport, tol Tolerances, hostMatch bool) []FigureVerdict {
	inBase := map[string]BaselineFigure{}
	for _, f := range base.Figures {
		inBase[f.Name] = f
	}
	var out []FigureVerdict
	for _, fam := range gatedFamilies() {
		t := toleranceOf(fam, tol)
		gates := fam.Class == ClassHostIndependent || hostMatch
		names, vals := gatedValues(fam, runs)
		var baseNames []string
		for _, f := range base.Figures {
			if f.Name == fam.Family || strings.HasPrefix(f.Name, fam.Family+"/") {
				baseNames = append(baseNames, f.Name)
			}
		}
		for _, n := range names {
			if !slices.Contains(baseNames, n) {
				baseNames = append(baseNames, n)
			}
		}
		for _, n := range baseNames {
			fv := FigureVerdict{Name: n, Family: fam.Family, Class: fam.Class, Tolerance: t, Floor: fam.Floor}
			got := vals[n]
			if len(got) > 0 {
				fv.Observed, fv.Spread = medianSpread(got)
			}
			b, held := inBase[n]
			few := false
			if fam.MinRuns > 0 {
				fewest := fam.fewestRuns(n, runs)
				fv.PollRuns, few = &fewest, fewest < fam.MinRuns
			}
			if few {
				if held {
					fv.Baseline, fv.BaselineSpread = b.Median, b.Spread
					if len(got) > 0 {
						fv.Delta = fv.Observed - b.Median
						if b.Median != 0 {
							fv.DeltaRatio = fv.Delta / math.Abs(b.Median)
						}
					}
				}
				fv.Status, fv.Note = PerfReported, tooFewNote(*fv.PollRuns, fam.MinRuns)
				out = append(out, fv)
				continue
			}
			if !held {
				fv.Status, fv.Note = PerfReported, "not in the baseline"
				out = append(out, fv)
				continue
			}
			fv.Baseline, fv.BaselineSpread = b.Median, b.Spread
			if fam.Class == ClassReported {
				if len(got) > 0 {
					fv.Delta = fv.Observed - b.Median
					if b.Median != 0 {
						fv.DeltaRatio = fv.Delta / math.Abs(b.Median)
					}
				}
				fv.Status, fv.Note = PerfReported, "never gates"
				out = append(out, fv)
				continue
			}
			if len(got) < len(runs) {
				fv.Note = fmt.Sprintf("not measured in %d of %d runs", len(runs)-len(got), len(runs))
				fv.Status = PerfReported
				if gates {
					fv.Status = PerfFail
				}
				out = append(out, fv)
				continue
			}
			fv.Delta = fv.Observed - b.Median
			if b.Median != 0 {
				fv.DeltaRatio = fv.Delta / math.Abs(b.Median)
			}
			if !gates {
				fv.Status, fv.Note = PerfReported, "another host than the baseline's"
				out = append(out, fv)
				continue
			}
			fv.Status, fv.Note = judge(fv, fam.TwoSided)
			out = append(out, fv)
		}
	}
	return out
}

// allowance is how far a gated figure may move from median, in its own unit:
// the tolerance's share of it, or the floor when that is more. The name is
// which of the two it is, for a reader.
func allowance(tolerance, floor, median float64) (float64, string) {
	if share := tolerance * math.Abs(median); share >= floor {
		return share, pct(tolerance) + " tolerance"
	}
	return floor, num(floor) + " ms floor"
}

// judge is a gated figure's status. It fails only when the median is past
// the tolerance and past the combined spread (the baseline's runs' plus the
// fresh runs'), so a figure whose own noise could hold the excess passes.
// Fresh runs that spread past the tolerance could not have seen a regression
// of that size, so read noisy rather than pass.
func judge(f FigureVerdict, twoSided bool) (PerfStatus, string) {
	tolAbs, name := allowance(f.Tolerance, f.Floor, f.Baseline)
	excess := f.Delta
	if twoSided {
		excess = math.Abs(f.Delta)
	}
	switch {
	case excess > tolAbs && excess > f.BaselineSpread+f.Spread:
		return PerfFail, fmt.Sprintf("past its %s and the runs' combined spread", name)
	case f.Spread > tolAbs:
		return PerfNoisy, fmt.Sprintf("the runs spread %s, past the %s: a regression this size could not be seen", num(f.Spread), name)
	case !twoSided && -f.Delta > tolAbs:
		return PerfImproved, "better than its tolerance: refresh the baseline"
	}
	return PerfPass, ""
}

// medianSpread is the median of xs and its spread, max less min.
func medianSpread(xs []float64) (float64, float64) {
	s := slices.Clone(xs)
	slices.Sort(s)
	n := len(s)
	med := s[n/2]
	if n%2 == 0 {
		med = (s[n/2-1] + s[n/2]) / 2
	}
	return med, s[n-1] - s[0]
}

// GenerateBaseline makes a baseline from runs measured with in. It refuses
// runs that are not clean, not in's fleet, or not from one known host; a run
// with an exact figure that is not 0; and, naming each, a gated figure whose
// runs spread past its tolerance, which a check could never gate.
func GenerateBaseline(in PerfInputs, runs []ScaleReport, tol Tolerances) (Baseline, error) {
	if reasons := invalidRuns(in, runs); len(reasons) > 0 {
		return Baseline{}, fmt.Errorf("the runs cannot make a baseline: %s", strings.Join(reasons, "; "))
	}
	host, one := runsHost(runs)
	switch {
	case host == nil:
		return Baseline{}, errors.New("the runs carry no host fingerprint (the lab ran on a daemon that is not this host): a baseline names its host")
	case !one:
		return Baseline{}, errors.New("the runs ran on more than one host: a baseline is one host's")
	}
	var bad []string
	for _, f := range exactVerdicts(runs) {
		if f.Status != PerfPass {
			bad = append(bad, fmt.Sprintf("%s reads %s %s", f.Name, num(f.Observed), f.Note))
		}
	}
	if len(bad) > 0 {
		return Baseline{}, fmt.Errorf("an exact figure is not 0, so the lab is not healthy enough to baseline: %s", strings.Join(bad, "; "))
	}
	for _, f := range ceilingVerdicts(runs) {
		if f.Status != PerfPass {
			bad = append(bad, fmt.Sprintf("%s reads %s against a ceiling of %s (%s)", f.Name, num(f.Observed), num(f.Tolerance), f.Note))
		}
	}
	if len(bad) > 0 {
		return Baseline{}, fmt.Errorf("a figure is past its ceiling, so the lab is not healthy enough to baseline: %s", strings.Join(bad, "; "))
	}
	b := Baseline{Inputs: in, Host: *host, Runs: len(runs)}
	b.Host.Build = runs[0].Build
	for _, fam := range gatedFamilies() {
		t := toleranceOf(fam, tol)
		names, vals := gatedValues(fam, runs)
		for _, n := range names {
			got := vals[n]
			if fam.MinRuns > 0 && fam.fewestRuns(n, runs) < fam.MinRuns {
				continue
			}
			gated := fam.Class != ClassReported
			if gated && len(got) < len(runs) {
				bad = append(bad, fmt.Sprintf("%s was measured in %d of %d runs", n, len(got), len(runs)))
				continue
			}
			med, spread := medianSpread(got)
			if limit, name := allowance(t, fam.Floor, med); gated && spread > limit {
				bad = append(bad, fmt.Sprintf("%s spread %s over a median of %s, past its %s", n, num(spread), num(med), name))
				continue
			}
			b.Figures = append(b.Figures, BaselineFigure{Name: n, Median: med, Spread: spread, Values: got})
		}
	}
	if len(bad) > 0 {
		return Baseline{}, fmt.Errorf("refusing to write the baseline: %s", strings.Join(bad, "; "))
	}
	return b, nil
}

// ReadSampleReports reads a sampling run's series (#1632) and returns the
// reports of its last n samples, refusing a failed sample among them.
func ReadSampleReports(r io.Reader, n int) ([]ScaleReport, error) {
	if n <= 0 {
		return nil, fmt.Errorf("read the last %d samples: want at least 1", n)
	}
	var samples []ScaleSample
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var s ScaleSample
		if err := json.Unmarshal(line, &s); err != nil {
			return nil, fmt.Errorf("read sample %d: %w", len(samples)+1, err)
		}
		samples = append(samples, s)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(samples) < n {
		return nil, fmt.Errorf("the series holds %d samples; the check reads the last %d", len(samples), n)
	}
	var out []ScaleReport
	for _, s := range samples[len(samples)-n:] {
		switch {
		case s.Error != "":
			return nil, fmt.Errorf("sample %d failed (%s): the last %d samples are not all figures", s.Seq, s.Error, n)
		case s.ScaleReport == nil:
			return nil, fmt.Errorf("sample %d carries no report", s.Seq)
		}
		out = append(out, *s.ScaleReport)
	}
	return out, nil
}

// WriteTable writes the verdict as the check prints it: the status, then
// each figure, failed and noisy rows first.
func (v PerfVerdict) WriteTable(w io.Writer) {
	fmt.Fprintf(w, "perf gate: %s (size %s, %d runs)\n", v.Status, v.Size, v.Runs)
	for _, r := range v.Invalid {
		fmt.Fprintf(w, "invalid: %s\n", r)
	}
	if len(v.Invalid) > 0 {
		return
	}
	switch {
	case v.HostMatch:
		fmt.Fprintf(w, "host: %s, the baseline's: every figure gates\n", v.Host)
	case v.Host == nil:
		fmt.Fprintf(w, "host: unknown; the baseline's is %s: host-dependent figures are reported, not gated\n", v.BaselineHost)
	default:
		fmt.Fprintf(w, "host: %s; the baseline's is %s: host-dependent figures are reported, not gated\n", v.Host, v.BaselineHost)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tFIGURE\tCLASS\tBASELINE\tOBSERVED\tDELTA\tSPREAD (BASE/RUNS)\tTOLERANCE\tPOLL RUNS\tNOTE")
	for _, f := range v.Figures {
		delta, spread, tol := num(f.Delta), "-", "0"
		switch f.Class {
		case ClassExact:
		case ClassCeiling:
			tol = "at most " + num(f.Tolerance)
		case ClassReported:
			if f.Baseline != 0 {
				delta = fmt.Sprintf("%+.1f%%", f.DeltaRatio*100)
			}
			spread, tol = num(f.BaselineSpread)+"/"+num(f.Spread), "-"
		default:
			if f.Baseline != 0 {
				delta = fmt.Sprintf("%+.1f%%", f.DeltaRatio*100)
			}
			spread = num(f.BaselineSpread) + "/" + num(f.Spread)
			tol = pct(f.Tolerance)
			if abs, _ := allowance(f.Tolerance, f.Floor, f.Baseline); f.Floor > 0 && abs == f.Floor {
				tol = num(f.Floor) + " ms"
			}
		}
		polls := "-"
		if f.PollRuns != nil {
			polls = strconv.Itoa(*f.PollRuns)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", f.Status, f.Name, f.Class, num(f.Baseline), num(f.Observed), delta, spread, tol, polls, f.Note)
	}
	tw.Flush()
}

func pct(f float64) string { return strconv.FormatFloat(f*100, 'f', -1, 64) + "%" }

// num prints a figure at a precision a reader compares by eye.
func num(f float64) string {
	if math.Abs(f) >= 1e5 {
		return strconv.FormatFloat(f, 'f', 0, 64)
	}
	return strconv.FormatFloat(f, 'g', 4, 64)
}

// PerfFacts is the gate's tables and sizes, as the docs render them.
type PerfFacts struct {
	Figures []PerfFigureFact `json:"figures"`
	Sizes   []PerfSizeFact   `json:"sizes"`
}

// PerfFigureFact is one figure family: its class, the tolerance it gates at
// (0 for the exact class, which must read 0; the ceiling itself for the
// ceiling class) and whether it is two-sided.
type PerfFigureFact struct {
	Family    string    `json:"family"`
	Class     PerfClass `json:"class"`
	Tolerance float64   `json:"tolerance"`
	Floor     float64   `json:"floor,omitempty"`
	TwoSided  bool      `json:"two_sided"`
	Unit      string    `json:"unit,omitempty"`
	About     string    `json:"about"`
}

// PerfSizeFact is one gated size and its baseline file.
type PerfSizeFact struct {
	Name       string `json:"name"`
	Scenario   string `json:"scenario"`
	Systems    int    `json:"systems"`
	WarmupS    int    `json:"warmup_seconds"`
	WindowS    int    `json:"window_seconds"`
	FleetReads int    `json:"fleet_reads"`
	File       string `json:"file"`
}

// PerfGateFacts is the gate's tables and sizes, for the docs.
func PerfGateFacts() PerfFacts {
	var out PerfFacts
	for _, f := range exactFamilies() {
		out.Figures = append(out.Figures, PerfFigureFact{Family: f.Family, Class: ClassExact, About: f.About})
	}
	for _, f := range ceilingFamilies() {
		out.Figures = append(out.Figures, PerfFigureFact{Family: f.Family, Class: ClassCeiling, Tolerance: f.Ceiling, Unit: f.Unit, About: f.About})
	}
	for _, f := range gatedFamilies() {
		out.Figures = append(out.Figures, PerfFigureFact{Family: f.Family, Class: f.Class, Tolerance: f.Tolerance,
			Floor: f.Floor, TwoSided: f.TwoSided, Unit: f.Unit, About: f.About})
	}
	for _, s := range lab.PerfSizes() {
		out.Sizes = append(out.Sizes, PerfSizeFact{Name: s.Name, Scenario: s.Scenario, Systems: s.Systems,
			WarmupS: int(s.Warmup.Seconds()), WindowS: int(s.Window.Seconds()), FleetReads: s.FleetReads, File: s.BaselineFile()})
	}
	return out
}

// PerfGateFactsJSON is PerfGateFacts as the docs read it
// (docs/src/generated/perfgate.json, written by make gen).
func PerfGateFactsJSON() ([]byte, error) {
	b, err := json.MarshalIndent(PerfGateFacts(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
