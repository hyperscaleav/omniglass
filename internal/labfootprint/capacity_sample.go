package labfootprint

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file is the pure part of the capacity measurement (#3454): what one
// read of GET /platform/capacity holds, how reads average, the host's CPU
// steal and load, and the JSON the run writes. Nothing here touches Docker,
// the clock or the network.

// EvaluationQueue is the capacity view's name for the rule evaluation
// pipeline's queue, the one this measurement is about.
const EvaluationQueue = "evaluation"

// CapacitySample is one read of the platform's capacity view.
type CapacitySample struct {
	At time.Time `json:"at"`
	// Queues is each queue's actual utilization (1 is every worker busy), for
	// the queues that reported one. A queue that reported nothing is absent,
	// never zero.
	Queues map[string]float64 `json:"queue_actual_utilization"`
	// EvaluationsPerSecond and its label are the view's own figure and where
	// the view says it came from.
	EvaluationsPerSecond      float64 `json:"evaluations_per_second"`
	EvaluationsPerSecondLabel string  `json:"evaluations_per_second_label"`
	// PipelineUtilization is the pipeline formula's own predicted busy share,
	// nil while the formula is incomplete (PipelineMissing says what is not
	// measured).
	PipelineUtilization *float64 `json:"pipeline_predicted_utilization,omitempty"`
	PipelineComplete    bool     `json:"pipeline_complete"`
	PipelineMissing     []string `json:"pipeline_missing,omitempty"`
	// SystemsCounted is the systems the view priced, by standard and by rate.
	SystemsCounted int      `json:"systems_counted"`
	FallingBehind  []string `json:"falling_behind,omitempty"`
	Bottleneck     string   `json:"bottleneck,omitempty"`
	// LoadAvg1 is the host's one minute load average at the read, nil when it
	// is not readable.
	LoadAvg1 *float64 `json:"host_load_avg_1m,omitempty"`
	// WorkingSetMiB is each lab container's memory at the read (anonymous plus
	// shared, as the scale measure counts it), MemoryTotalMiB their sum. Absent
	// when the containers could not be read.
	WorkingSetMiB  map[string]float64 `json:"container_working_set_mib,omitempty"`
	MemoryTotalMiB float64            `json:"memory_total_mib,omitempty"`
}

// capacityRead is the part of the view's JSON this measurement reads.
type capacityRead struct {
	Queues []struct {
		Queue             string   `json:"queue"`
		ActualUtilization *float64 `json:"actual_utilization"`
	} `json:"queues"`
	EvaluationsPerSecond      float64  `json:"evaluations_per_second"`
	EvaluationsPerSecondLabel string   `json:"evaluations_per_second_label"`
	SystemsPricedByStandard   int      `json:"systems_priced_by_standard"`
	SystemsPricedByRate       int      `json:"systems_priced_by_rate"`
	FallingBehind             []string `json:"falling_behind"`
	Bottleneck                string   `json:"bottleneck"`
	Pipeline                  struct {
		Complete    bool     `json:"complete"`
		Missing     []string `json:"missing"`
		Utilization *float64 `json:"utilization"`
	} `json:"pipeline"`
}

// ParseCapacity reads one capacity view answer, taken at at.
func ParseCapacity(body []byte, at time.Time) (CapacitySample, error) {
	var v capacityRead
	if err := json.Unmarshal(body, &v); err != nil {
		return CapacitySample{}, fmt.Errorf("read the capacity view: %w", err)
	}
	if len(v.Queues) == 0 {
		return CapacitySample{}, errors.New("read the capacity view: it lists no queues")
	}
	s := CapacitySample{
		At: at, Queues: map[string]float64{},
		EvaluationsPerSecond: v.EvaluationsPerSecond, EvaluationsPerSecondLabel: v.EvaluationsPerSecondLabel,
		PipelineUtilization: v.Pipeline.Utilization, PipelineComplete: v.Pipeline.Complete, PipelineMissing: v.Pipeline.Missing,
		SystemsCounted: v.SystemsPricedByStandard + v.SystemsPricedByRate,
		FallingBehind:  v.FallingBehind, Bottleneck: v.Bottleneck,
	}
	for _, q := range v.Queues {
		if q.ActualUtilization != nil {
			s.Queues[q.Queue] = *q.ActualUtilization
		}
	}
	return s, nil
}

// CapacityMean is the samples' average. A figure is averaged over the
// samples that carry it, and its count says how many that was.
type CapacityMean struct {
	Samples int `json:"samples"`
	// EvaluationActual is the evaluation queue's mean actual utilization, the
	// figure the Actual bar on Platform health > Capacity shows; nil when no
	// sample carried one.
	EvaluationActual *float64 `json:"evaluation_actual_utilization"`
	// Queues is each queue's mean actual utilization, QueueSamples the samples
	// it was read in.
	Queues       map[string]float64 `json:"queue_actual_utilization"`
	QueueSamples map[string]int     `json:"queue_samples"`
	// EvaluationsPerSecond is the mean of the view's figure.
	EvaluationsPerSecond float64 `json:"evaluations_per_second"`
	// PipelinePredicted is the mean of the formula's predicted utilization over
	// the samples that had one, PipelinePredictedSamples how many.
	PipelinePredicted        *float64 `json:"pipeline_predicted_utilization"`
	PipelinePredictedSamples int      `json:"pipeline_predicted_samples"`
	// SystemsCounted is the largest count the view gave in the window.
	SystemsCounted int      `json:"systems_counted"`
	LoadAvg1       *float64 `json:"host_load_avg_1m"`
	// WorkingSetMiB is each container's mean memory and MemoryTotalMiB the
	// mean of the totals, over the reads that carry them.
	WorkingSetMiB  map[string]float64 `json:"container_working_set_mib,omitempty"`
	MemoryTotalMiB float64            `json:"memory_total_mib,omitempty"`
}

// MeanCapacity averages samples.
func MeanCapacity(samples []CapacitySample) CapacityMean {
	m := CapacityMean{Samples: len(samples), Queues: map[string]float64{}, QueueSamples: map[string]int{}}
	var evalSum, pipeSum, loadSum, memSum float64
	var loads, mems int
	sets := map[string]float64{}
	setN := map[string]int{}
	for _, s := range samples {
		if len(s.WorkingSetMiB) > 0 {
			memSum += s.MemoryTotalMiB
			mems++
		}
		for c, v := range s.WorkingSetMiB {
			sets[c] += v
			setN[c]++
		}
		for q, u := range s.Queues {
			m.Queues[q] += u
			m.QueueSamples[q]++
		}
		evalSum += s.EvaluationsPerSecond
		if s.PipelineUtilization != nil {
			pipeSum += *s.PipelineUtilization
			m.PipelinePredictedSamples++
		}
		if s.LoadAvg1 != nil {
			loadSum += *s.LoadAvg1
			loads++
		}
		m.SystemsCounted = max(m.SystemsCounted, s.SystemsCounted)
	}
	for q, sum := range m.Queues {
		m.Queues[q] = sum / float64(m.QueueSamples[q])
	}
	if u, ok := m.Queues[EvaluationQueue]; ok {
		m.EvaluationActual = &u
	}
	if len(samples) > 0 {
		m.EvaluationsPerSecond = evalSum / float64(len(samples))
	}
	if m.PipelinePredictedSamples > 0 {
		p := pipeSum / float64(m.PipelinePredictedSamples)
		m.PipelinePredicted = &p
	}
	if loads > 0 {
		l := loadSum / float64(loads)
		m.LoadAvg1 = &l
	}
	if mems > 0 {
		m.MemoryTotalMiB = memSum / float64(mems)
		m.WorkingSetMiB = map[string]float64{}
		for c, sum := range sets {
			m.WorkingSetMiB[c] = sum / float64(setN[c])
		}
	}
	return m
}

// CPUTimes is the host's cumulative CPU time, in clock ticks, from the first
// line of /proc/stat.
type CPUTimes struct {
	Total uint64
	Steal uint64
}

// ParseCPUStat reads the aggregate "cpu" line of a /proc/stat. Total is
// user, nice, system, idle, iowait, irq, softirq and steal; the guest
// columns are already inside user and nice.
func ParseCPUStat(r io.Reader) (CPUTimes, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || f[0] != "cpu" {
			continue
		}
		if len(f) < 5 {
			return CPUTimes{}, errors.New("the cpu line of /proc/stat is short")
		}
		var t CPUTimes
		for i, col := range f[1:] {
			if i >= 8 {
				break
			}
			n, err := strconv.ParseUint(col, 10, 64)
			if err != nil {
				return CPUTimes{}, fmt.Errorf("the cpu line of /proc/stat: %w", err)
			}
			t.Total += n
			if i == 7 {
				t.Steal = n
			}
		}
		return t, nil
	}
	return CPUTimes{}, errors.New("no cpu line in /proc/stat")
}

// StealShare is the share of the CPU time between two readings that the
// hypervisor took (steal over total), and false when no time passed.
func StealShare(from, to CPUTimes) (float64, bool) {
	if to.Total <= from.Total || to.Steal < from.Steal {
		return 0, false
	}
	return float64(to.Steal-from.Steal) / float64(to.Total-from.Total), true
}

// ParseLoadAvg reads the one minute load average from a /proc/loadavg.
func ParseLoadAvg(s string) (float64, error) {
	f := strings.Fields(s)
	if len(f) < 3 {
		return 0, errors.New("/proc/loadavg is short")
	}
	return strconv.ParseFloat(f[0], 64)
}

// CapacityHost is what the run read of the machine the lab ran on.
type CapacityHost struct {
	Fingerprint *Fingerprint `json:"fingerprint,omitempty"`
	// CPUStealShare is steal over total CPU time across the whole run of
	// samples (the first read to the last); nil with NotRead saying why.
	CPUStealShare *float64 `json:"cpu_steal_share"`
	LoadAvg1Start *float64 `json:"load_avg_1m_start"`
	LoadAvg1End   *float64 `json:"load_avg_1m_end"`
	NotRead       string   `json:"not_read,omitempty"`
}

// StandardCount is how many systems a lab has of a standard.
type StandardCount struct {
	Standard string `json:"standard"`
	Systems  int    `json:"systems"`
}

// ParseStandardCounts reads the "<standard>|<count>" lines of the systems
// per standard query. A system with no standard reads under "(none)". The
// answer is sorted by standard.
func ParseStandardCounts(out string) ([]StandardCount, error) {
	var rows []StandardCount
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, n, ok := strings.Cut(line, "|")
		if !ok {
			return nil, fmt.Errorf("systems per standard: %q is not <standard>|<count>", line)
		}
		c, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return nil, fmt.Errorf("systems per standard: %w", err)
		}
		if name == "" {
			name = "(none)"
		}
		rows = append(rows, StandardCount{Standard: name, Systems: c})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Standard < rows[j].Standard })
	return rows, nil
}

// SystemsByStandardSQL counts the lab's systems by standard, leaving out the
// platform's own system (see fleetSizeSQL).
const SystemsByStandardSQL = `select coalesce(st.name, ''), count(*)
from system s
left join standard st on st.id = s.standard_id
left join system_type t on t.id = s.system_type_id
where t.id is null or not (t.namespace = 'builtin' and t.name = 'platform')
group by 1 order by 1`

// CapacityReport is the JSON one capacity run writes.
type CapacityReport struct {
	Build    string `json:"build"`
	Scenario string `json:"scenario"`
	// LabScenario is the scenario the lab actually ran: the asked one, or
	// "empty" for a size of 0, which is an install with no systems.
	LabScenario string    `json:"lab_scenario"`
	Started     time.Time `json:"started"`
	// Systems is the size the run asked for; SystemsInDatabase what the lab's
	// database held when the window opened.
	Systems           int             `json:"systems"`
	SystemsInDatabase int             `json:"systems_in_database"`
	SystemsByStandard []StandardCount `json:"systems_by_standard"`
	Sites             int             `json:"sites"`
	Components        int             `json:"components"`
	Tasks             int             `json:"tasks"`

	WarmupS      int `json:"warmup_seconds"`
	WindowS      int `json:"window_seconds"`
	SampleEveryS int `json:"sample_every_seconds"`

	Mean    CapacityMean     `json:"mean"`
	Host    CapacityHost     `json:"host"`
	Samples []CapacitySample `json:"samples"`
	// ReadErrors names each read of the view that failed and was left out of
	// the average.
	ReadErrors []string `json:"read_errors,omitempty"`
}

// SummarizeCapacity is the report for one run's samples.
func SummarizeCapacity(r CapacityReport) CapacityReport {
	r.Mean = MeanCapacity(r.Samples)
	if r.Samples == nil {
		r.Samples = []CapacitySample{}
	}
	if r.SystemsByStandard == nil {
		r.SystemsByStandard = []StandardCount{}
	}
	return r
}

// Table is a short reading of the run for a terminal.
func (r CapacityReport) Table() string {
	var b strings.Builder
	fmt.Fprintf(&b, "capacity: build %s, scenario %s, %d systems (%d in the database), %d samples over %ds after a %ds warm-up\n",
		r.Build, r.Scenario, r.Systems, r.SystemsInDatabase, r.Mean.Samples, r.WindowS, r.WarmupS)
	pct := func(p *float64) string {
		if p == nil {
			return "not reported"
		}
		return fmt.Sprintf("%.2f%%", *p*100)
	}
	fmt.Fprintf(&b, "  evaluation actual            %s\n", pct(r.Mean.EvaluationActual))
	fmt.Fprintf(&b, "  evaluations a second         %.2f\n", r.Mean.EvaluationsPerSecond)
	fmt.Fprintf(&b, "  pipeline predicted           %s\n", pct(r.Mean.PipelinePredicted))
	qs := make([]string, 0, len(r.Mean.Queues))
	for q := range r.Mean.Queues {
		qs = append(qs, q)
	}
	sort.Strings(qs)
	for _, q := range qs {
		v := r.Mean.Queues[q]
		fmt.Fprintf(&b, "  queue %-22s %s\n", q, pct(&v))
	}
	fmt.Fprintf(&b, "  host CPU steal               %s\n", pct(r.Host.CPUStealShare))
	fmt.Fprintf(&b, "  containers memory            %.0f MiB\n", r.Mean.MemoryTotalMiB)
	for _, s := range r.SystemsByStandard {
		fmt.Fprintf(&b, "  standard %-19s %d systems\n", s.Standard, s.Systems)
	}
	return b.String()
}
