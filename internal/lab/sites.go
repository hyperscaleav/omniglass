package lab

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SiteState is how far one site of a scale lab has come: whether its outpost's
// simulator has connected, how many of its components the simulator lists of
// those the plan gives the site, how many of them are up (running, with
// every endpoint the outpost dials reading up but the planted faults), and how
// many its simulator reports impaired, which are down by an injected fault and
// not waited on.
type SiteState struct {
	Outpost   string
	Connected bool
	Want      int
	Listed    int
	Up        int
	// Impaired counts the listed components the simulator reports impaired (an
	// unplugged camera): down by an injected fault, accounted for, never in Up.
	Impaired int
	// NotUp names the components listed but not up yet, each with its
	// loopback address (a name is unique only within its system).
	NotUp []string
}

// Ready reports whether the site is all the way up.
func (s SiteState) Ready() bool {
	return s.Connected && s.Listed == s.Want && s.Up+s.Impaired == s.Want
}

// linkImpaired reports whether a component's stored impairment cuts or shapes
// its link. Faults inside it (#3175) leave it answering, so a component with
// only those is read like any other.
func linkImpaired(raw json.RawMessage) bool {
	var imp struct {
		Unplugged bool    `json:"unplugged"`
		LatencyMs int     `json:"latency_ms"`
		JitterMs  int     `json:"jitter_ms"`
		LossPct   float64 `json:"loss_pct"`
		RateKbit  int     `json:"rate_kbit"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &imp) != nil {
		return false
	}
	return imp.Unplugged || imp.LatencyMs > 0 || imp.JitterMs > 0 || imp.LossPct > 0 || imp.RateKbit > 0
}

// reachConcurrency bounds the reachability reads one poll makes at once.
const reachConcurrency = 16

// readSites reads every site's outpost simulator, and the reachability of each
// running component not already up; up latches the components seen up, so a
// poll reads only what is still coming up.
// A component in faulted (by name) is impaired on purpose and counts as up
// once its simulator runs it. A component its simulator reports impaired now
// (an impairment on its record, or one the simulator applies) is down by an
// injected fault: counted apart, never waited on, and read afresh each poll so
// plugging it back in makes it wait like any other.
func readSites(ctx context.Context, c *http.Client, base string, outposts []SiteOutpost, planted, faulted map[string]bool, up map[string]bool) ([]SiteState, error) {
	type device struct {
		ComponentID string          `json:"component_id"`
		Component   string          `json:"component"`
		Address     string          `json:"address"`
		Status      string          `json:"status"`
		Impairment  json.RawMessage `json:"impairment"`
		Impaired    bool            `json:"impaired"`
	}
	sims := make([][]device, len(outposts))
	impaired := map[string]bool{}
	states := make([]SiteState, len(outposts))
	var check []string
	for i, n := range outposts {
		var sim struct {
			Connected bool     `json:"connected"`
			Devices   []device `json:"devices"`
		}
		if err := getJSON(ctx, c, base+"/api/v1/outposts/"+n.Name+"/simulation", &sim); err != nil {
			return nil, err
		}
		sims[i] = sim.Devices
		states[i] = SiteState{Outpost: n.Name, Connected: sim.Connected, Want: n.Components, Listed: len(sim.Devices)}
		for _, d := range sim.Devices {
			switch {
			case !sim.Connected:
			case d.Status == "running" && (d.Impaired || linkImpaired(d.Impairment)):
				impaired[d.ComponentID] = true
			case up[d.ComponentID]:
			case faulted[d.Component]:
				up[d.ComponentID] = true
			case d.Status == "running":
				check = append(check, d.ComponentID)
			}
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errs []error
	sem := make(chan struct{}, reachConcurrency)
	for _, id := range check {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			n, err := readReach(ctx, c, base, id, planted, false)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			if n.Up == n.Endpoints {
				up[id] = true
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	for i := range states {
		for _, d := range sims[i] {
			if impaired[d.ComponentID] {
				states[i].Impaired++
			} else if up[d.ComponentID] {
				states[i].Up++
			} else {
				name := d.Component + " at " + d.Address
				if d.Status == "failed" {
					// Its simulator tried and could not: more waiting is not
					// what brings it up.
					name += " (did not start)"
				}
				states[i].NotUp = append(states[i].NotUp, name)
			}
		}
	}
	return states, nil
}

// SitesSummary is one progress line over every site.
func SitesSummary(states []SiteState) string {
	ready, up, want, impaired := 0, 0, 0, 0
	for _, s := range states {
		if s.Ready() {
			ready++
		}
		up += s.Up
		impaired += s.Impaired
		want += s.Want
	}
	line := fmt.Sprintf("%d of %d sites up; %d of %d simulated components up", ready, len(states), up, want)
	if impaired > 0 {
		line += fmt.Sprintf(", %d down by an injected fault", impaired)
	}
	return line
}

// notUpShown is how many of a site's components a timeout names before it
// counts the rest.
const notUpShown = 20

// FormatSitesNotUp names every site not up and why: a simulator never
// connected, components its simulator does not list yet, or the components
// that are not up, the first notUpShown by name.
func FormatSitesNotUp(states []SiteState) string {
	var b strings.Builder
	for _, s := range states {
		if s.Ready() {
			continue
		}
		fmt.Fprintf(&b, "\n  %s: ", s.Outpost)
		switch {
		case !s.Connected:
			fmt.Fprintf(&b, "its simulator has not connected (0 of %d components up)", s.Want)
			continue
		case s.Listed < s.Want:
			fmt.Fprintf(&b, "its simulator lists %d of its %d components; ", s.Listed, s.Want)
		}
		fmt.Fprintf(&b, "%d of %d components not up", s.Want-s.Up-s.Impaired, s.Want)
		if s.Impaired > 0 {
			fmt.Fprintf(&b, " (and %d down by an injected fault, not waited on)", s.Impaired)
		}
		if len(s.NotUp) == 0 {
			continue
		}
		names := s.NotUp
		more := 0
		if len(names) > notUpShown {
			names, more = names[:notUpShown], len(names)-notUpShown
		}
		fmt.Fprintf(&b, ": %s", strings.Join(names, ", "))
		if more > 0 {
			fmt.Fprintf(&b, ", and %d more", more)
		}
	}
	return b.String()
}

// waitSites waits until every site's outpost simulates all of the site's
// components and each of them is up, printing progress as it moves and, once
// it stops moving, where it is stuck. Past the wait it names what is not up.
func (r *Runner) waitSites(ctx context.Context, lab *Lab, c *http.Client, cfg Config) error {
	planted := map[string]bool{}
	for _, l := range cfg.PlantedFaults {
		planted[l] = true
	}
	up := map[string]bool{}
	faulted := map[string]bool{}
	for _, c := range cfg.Faulted {
		faulted[c] = true
	}
	last := make([]SiteState, len(cfg.SiteOutposts))
	for i, n := range cfg.SiteOutposts {
		last[i] = SiteState{Outpost: n.Name, Want: n.Components}
	}
	var lastLine string
	stallAfter := cmp.Or(r.StallAfter, defaultStallAfter)
	moved, stalled := time.Now(), false
	err := r.waitFor(ctx, "every site's outpost to collect from its components", func() (ready bool, _ error) {
		for _, n := range cfg.SiteOutposts {
			id := lab.ID(n.Name)
			if st, err := r.Engine.Inspect(ctx, id); err == nil && !st.Running && !st.Restarting {
				return false, r.stopped(ctx, n.Name, id, st)
			}
		}
		defer func() {
			if !ready && !stalled && time.Since(moved) >= stallAfter {
				stalled = true
				r.sayStalled(ctx, lab, stallAfter, last)
			}
		}()
		states, err := readSites(ctx, c, lab.BaseURL, cfg.SiteOutposts, planted, faulted, up)
		if err != nil {
			return false, nil
		}
		last = states
		line := SitesSummary(states)
		if cfg.Sandbox {
			// Its one outpost is not a site.
			_, line, _ = strings.Cut(line, "; ")
		}
		if line != lastLine {
			r.step("sites", line)
			lastLine = line
			moved, stalled = time.Now(), false
		}
		for _, s := range states {
			if !s.Ready() {
				return false, nil
			}
		}
		return true, nil
	})
	if errors.Is(err, errTimedOut) || errors.Is(err, context.DeadlineExceeded) {
		return &SitesNotUpError{Timeout: cfg.ScaleRun.Timeout, Sandbox: cfg.Sandbox, States: last}
	}
	return err
}

// SitesNotUpError is a scale lab that did not come up in time: what it
// waited for last, and how far every site had come.
type SitesNotUpError struct {
	// Sandbox says it was a sandbox (#3945), not a scale lab.
	Sandbox bool
	Timeout time.Duration
	// Stage, when set, is the bring-up's stage the time ran out in, before
	// the sites were waited on.
	Stage  string
	States []SiteState
}

func (e *SitesNotUpError) Error() string {
	what := "scale lab"
	if e.Sandbox {
		what = "sandbox"
	}
	head := fmt.Sprintf("The %s did not come up within %s", what, e.Timeout)
	if e.Stage != "" {
		head += ": the time ran out " + e.Stage
	}
	notUp := FormatSitesNotUp(e.States)
	if e.Sandbox {
		notUp = printable(notUp)
	}
	return head + ". Not up:" + notUp
}

func (e *SitesNotUpError) Unwrap() error { return errTimedOut }
