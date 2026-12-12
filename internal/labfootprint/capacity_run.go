package labfootprint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// CapacityProject is the compose project a capacity lab runs in, apart from
// the scale lab's, so a capacity run and a scale lab never find each other's
// leftovers.
const CapacityProject = "omniglass-capacity"

// DefaultCapacityEvery is how often the capacity view is read in the window.
const DefaultCapacityEvery = 30 * time.Second

// CapacityConfig is one capacity measurement (#3454): a lab brought up at a
// size, left to warm up, then the platform's own capacity view read on an
// interval across a window.
type CapacityConfig struct {
	// Binary is the omniglass binary whose `lab run` brings the lab up and
	// takes it down after. Empty reads the scale lab already running.
	Binary   string
	Scenario string
	// Systems is the size; 0 is an install with no systems (the empty
	// scenario), with the platform's own rules.
	Systems      int
	Image        string
	DockerHost   string
	ReadyTimeout time.Duration
	Warmup       time.Duration
	Window       time.Duration
	// Every is the time between reads of the view.
	Every       time.Duration
	Out, LabLog io.Writer
}

// CapacitySamples is how many reads a window of this length holds: one at
// the end of each interval.
func CapacitySamples(window, every time.Duration) int {
	if every <= 0 || window < every {
		return 0
	}
	return int(window / every)
}

// capacityRunArgs is the `lab run` a capacity bring-up execs: the scenario
// at its size, or for a size of 0 the empty install, on a free port, held
// for the process pid.
func capacityRunArgs(cfg CapacityConfig, ready string, pid int) []string {
	args := []string{"lab", "run", "--project", CapacityProject, "--port", "0", "--ready-file", ready, "--while-pid", strconv.Itoa(pid),
		"--ready-timeout", cfg.ReadyTimeout.String()}
	if cfg.Systems > 0 {
		args = append(args, "--scenario", cfg.Scenario, "--systems", strconv.Itoa(cfg.Systems))
	} else {
		args = append(args, "--scenario", lab.EmptyScenario, "--ephemeral")
	}
	if cfg.Image != "" {
		args = append(args, "--image", cfg.Image)
	}
	return args
}

// MeasureCapacity brings a lab up (or finds the one running), waits the
// warm-up, reads the capacity view across the window and tears the lab down.
func MeasureCapacity(ctx context.Context, cfg CapacityConfig) (rep CapacityReport, err error) {
	dc, err := client.New(client.WithHost(cfg.DockerHost))
	if err != nil {
		return CapacityReport{}, fmt.Errorf("docker: %w", err)
	}
	defer dc.Close()
	h := &harness{
		cfg:  Config{Project: capacityProject(cfg), Out: cfg.Out, LabLog: cfg.LabLog},
		dc:   dc,
		http: &http.Client{Timeout: 2 * time.Minute},
	}
	if cfg.Binary != "" {
		stop, err := h.bringUpLab(ctx, cfg.Binary, cfg.Scenario, cfg.Systems, func(ready string, pid int) []string {
			return capacityRunArgs(cfg, ready, pid)
		})
		if err != nil {
			return CapacityReport{}, err
		}
		defer func() {
			if derr := stop(); derr != nil && err == nil {
				err = derr
			}
		}()
	}
	return h.measureCapacity(ctx, cfg)
}

func (h *harness) measureCapacity(ctx context.Context, cfg CapacityConfig) (CapacityReport, error) {
	l, err := h.discoverLab(ctx, false)
	if err != nil {
		return CapacityReport{}, err
	}
	h.env = map[string]string{"LAB_DB": l.db, "LAB_SERVER": l.server}
	base, err := h.hostURL(ctx, l.server)
	if err != nil {
		return CapacityReport{}, err
	}
	h.env["LAB_HOST_URL"] = base
	tok, err := h.signIn(ctx, base)
	if err != nil {
		return CapacityReport{}, err
	}
	h.env["LAB_TOKEN"] = tok
	h.tokens = newTokenSource(tok, func(ctx context.Context) (string, error) { return h.signIn(ctx, base) })

	rep := CapacityReport{
		Scenario: cfg.Scenario, LabScenario: l.labels[lab.LabelLabScenario], Systems: cfg.Systems, Sites: len(l.outposts),
		WarmupS: int(cfg.Warmup.Seconds()), WindowS: int(cfg.Window.Seconds()), SampleEveryS: int(cfg.Every.Seconds()),
	}
	if cfg.Binary == "" {
		fleet, err := lab.FleetOf(l.labels)
		if err != nil {
			return CapacityReport{}, err
		}
		rep.Scenario, rep.LabScenario, rep.Systems = fleet.Scenario, fleet.Scenario, fleet.Systems
	}
	if img, err := h.dc.ImageInspect(ctx, l.image); err == nil && img.Config != nil {
		rep.Build = img.Config.Labels[lab.VersionLabel]
	}
	local := cfg.DockerHost == "" || lab.IsLocal(cfg.DockerHost)
	h.say("ready: %s at %d systems; warming up for %s", rep.LabScenario, rep.Systems, cfg.Warmup)
	if err := sleep(ctx, cfg.Warmup); err != nil {
		return CapacityReport{}, err
	}

	rep.Started = time.Now().UTC()
	if err := h.readFleetCounts(ctx, &rep); err != nil {
		return CapacityReport{}, err
	}
	var host hostReader
	if local {
		f := ReadFingerprint()
		rep.Host.Fingerprint = &f
		host = hostReader{statPath: "/proc/stat", loadPath: "/proc/loadavg"}
	}
	first, firstErr := host.cpu()
	rep.Host.LoadAvg1Start = host.load()

	n := CapacitySamples(cfg.Window, cfg.Every)
	h.say("sampling the capacity view %d times, every %s", n, cfg.Every)
	tick := time.NewTicker(cfg.Every)
	defer tick.Stop()
	for i := 1; i <= n; i++ {
		select {
		case <-ctx.Done():
			return CapacityReport{}, ctx.Err()
		case <-tick.C:
		}
		var raw []byte
		if raw, err = h.capacityView(ctx); err == nil {
			var s CapacitySample
			if s, err = ParseCapacity(raw, time.Now().UTC()); err == nil {
				s.LoadAvg1 = host.load()
				s.WorkingSetMiB, s.MemoryTotalMiB = h.memoryMiB(ctx, l)
				rep.Samples = append(rep.Samples, s)
				h.say("sample %d/%d: evaluation actual %s, %.2f evaluations/s", i, n, shownPct(s.Queues, EvaluationQueue), s.EvaluationsPerSecond)
				continue
			}
		}
		rep.ReadErrors = append(rep.ReadErrors, fmt.Sprintf("sample %d: %v", i, err))
		h.say("sample %d/%d failed: %v", i, n, err)
	}

	switch {
	case !local:
		rep.Host.NotRead = "the lab's Docker daemon is not on this machine"
	case firstErr != nil:
		rep.Host.NotRead = firstErr.Error()
	default:
		last, lerr := host.cpu()
		if lerr != nil {
			rep.Host.NotRead = lerr.Error()
		} else if share, ok := StealShare(first, last); ok {
			rep.Host.CPUStealShare = &share
		} else {
			rep.Host.NotRead = "no CPU time passed between the two readings"
		}
	}
	rep.Host.LoadAvg1End = host.load()
	if len(rep.Samples) == 0 {
		return CapacityReport{}, fmt.Errorf("no read of the capacity view succeeded: %s", strings.Join(rep.ReadErrors, "; "))
	}
	return SummarizeCapacity(rep), nil
}

func shownPct(q map[string]float64, name string) string {
	if v, ok := q[name]; ok {
		return fmt.Sprintf("%.2f%%", v*100)
	}
	return "not reported"
}

// capacityView is GET /platform/capacity as the lab's dev admin.
func (h *harness) capacityView(ctx context.Context) ([]byte, error) {
	code, status, body, err := h.fetch(ctx, h.env["LAB_HOST_URL"]+"/api/v1/platform/capacity")
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, statusError(status, body)
	}
	return body, nil
}

// readFleetCounts reads the fleet the lab holds when the window opens: its
// systems, components, tasks and systems per standard.
func (h *harness) readFleetCounts(ctx context.Context, rep *CapacityReport) error {
	fleet, err := h.psql(ctx, fleetSizeSQL)
	if err != nil {
		return fmt.Errorf("read the fleet's size: %w", err)
	}
	f := strings.Split(strings.TrimSpace(fleet), "|")
	if len(f) != 3 {
		return fmt.Errorf("read the fleet's size: %q is not three counts", strings.TrimSpace(fleet))
	}
	rep.SystemsInDatabase, _ = strconv.Atoi(f[0])
	rep.Components, _ = strconv.Atoi(f[1])
	rep.Tasks, _ = strconv.Atoi(f[2])
	out, err := h.psql(ctx, SystemsByStandardSQL)
	if err != nil {
		return fmt.Errorf("read the systems per standard: %w", err)
	}
	if rep.SystemsByStandard, err = ParseStandardCounts(out); err != nil {
		return err
	}
	return nil
}

// hostReader reads the machine's own CPU time and load; its zero value
// reads nothing.
type hostReader struct{ statPath, loadPath string }

func (r hostReader) cpu() (CPUTimes, error) {
	if r.statPath == "" {
		return CPUTimes{}, errors.New("not read")
	}
	f, err := os.Open(r.statPath)
	if err != nil {
		return CPUTimes{}, err
	}
	defer f.Close()
	return ParseCPUStat(f)
}

func (r hostReader) load() *float64 {
	if r.loadPath == "" {
		return nil
	}
	b, err := os.ReadFile(r.loadPath)
	if err != nil {
		return nil
	}
	l, err := ParseLoadAvg(string(b))
	if err != nil {
		return nil
	}
	return &l
}

// capacityProject is the project the run's lab is in: its own when it brings
// one up, the scale lab's when it reads the one already running.
func capacityProject(cfg CapacityConfig) string {
	if cfg.Binary == "" {
		return lab.ScaleProject
	}
	return CapacityProject
}

// memoryMiB is each lab container's working set in MiB and their sum; nil
// when a container could not be read.
func (h *harness) memoryMiB(ctx context.Context, l scaleLab) (map[string]float64, float64) {
	use, err := h.readUsage(ctx, l)
	if err != nil {
		return nil, 0
	}
	out := map[string]float64{}
	var total float64
	for name, u := range use {
		mib := float64(u.WorkingSetBytes()) / (1 << 20)
		out[name] = mib
		total += mib
	}
	return out, total
}
