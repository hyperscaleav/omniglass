//go:build labintegration

// The lab against a real Docker daemon: the integration test that closes the
// runner's capability gate (the fake-engine tests are its checkpoint). It
// needs the image `make` builds (omniglass:dev-<build id>, tagged beside
// omniglass:dev), or the one OMNIGLASS_LAB_IMAGE names, and runs through make
// test-lab.
// Everything it creates carries a project name of its own, so it never meets
// a person's lab on the same daemon, and it removes only that project.
package lab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcheck"
)

// labTestBuild is the build id make test-lab hands the tests: the build id of
// the image and binary its `all` just built, which the lab selects its own
// image by (#1422). Empty when the tests run on their own.
func labTestBuild() string { return os.Getenv("OMNIGLASS_LAB_TEST_BUILD") }

// labTestChoice is the image these tests run, selected the way `lab run`
// selects it: omniglass:dev-<build id> for the build make test-lab built.
// OMNIGLASS_LAB_IMAGE names another instead (a private tag for a run that
// must not rebuild); with neither, the shared omniglass:dev. An image named
// either way is held to the build id it carries, so it is checked the way a
// dev image is.
func labTestChoice(t *testing.T, ctx context.Context, eng Engine) ImageChoice {
	t.Helper()
	ref := os.Getenv("OMNIGLASS_LAB_IMAGE")
	if ref == "" && labTestBuild() != "" {
		c, err := SelectImage(labTestBuild(), "", "")
		if err != nil {
			t.Fatal(err)
		}
		ref = c.Ref
	}
	if ref == "" {
		ref = DevImage
	}
	info, found, err := eng.InspectImage(ctx, ref)
	if err != nil || !found {
		t.Fatalf("the image %s (run make first): found %v, %v", ref, found, err)
	}
	v := info.Labels[VersionLabel]
	return ImageChoice{Ref: ref, WantVersion: v, Why: "built by make beside this binary", BinaryVersion: v}
}

// corporateLabConfig is a learner's corporate lab at size systems with its scene
// (#2932, ADR-2863), as lab run --scenario corporate --systems N --scene brings
// it up: an outpost per site and a pusher token each, minted once so a re-run
// of the config reuses them, and the scene's planted and impaired components.
func corporateLabConfig(t *testing.T, systems int) Config {
	t.Helper()
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	cfg.Scenario, cfg.Systems, cfg.Scene, cfg.Cadence = "corporate", systems, "training", CadenceLab
	for _, site := range plan.Sites {
		name := scenario.SiteOutpost(site.Name)
		token := "lab-it-" + name
		cfg.SiteOutposts = append(cfg.SiteOutposts, SiteOutpost{Name: name, Token: token, TokenHash: tokenHash(token), Components: site.Simulated()})
		for _, p := range site.Pushers {
			if p.IsComponent() {
				continue
			}
			tok := "lab-it-push-" + p.Name
			cfg.Pushers = append(cfg.Pushers, Pusher{Name: p.Name, Profile: p.Profile, Outpost: name, Token: tok, TokenHash: tokenHash(tok), TokenPrefix: "labitpsh"})
		}
	}
	faults, err := devseed.ScenePlantedFaults("training", plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range faults {
		cfg.PlantedFaults = append(cfg.PlantedFaults, f.Label)
	}
	if cfg.Faulted, err = devseed.SceneFaulted("training", plan); err != nil {
		t.Fatal(err)
	}
	cfg.ScaleRun = &ScaleRun{
		Shape: func(n int) (int, int, error) {
			p, err := scenario.Resolve(m, cat, n)
			if err != nil {
				return 0, 0, err
			}
			return len(p.Sites), p.Totals.Components - p.Totals.Passive, nil
		},
		MinSystems: scenario.MinSystems(m), MaxSystems: scenario.MaxSystems, Cost: MeasuredCost, Timeout: 20 * time.Minute,
	}
	return cfg
}

// corporateTierGaps are devseed.TierGaps as the corporate world holds them
// (#2932, with the dev fleet gone in #2935 this is the only list in use): the
// account-wide scheduling service is an observing component like the meeting platform, its
// room values fanning out to the systems (#1515), and the gooseneck carries a
// collected class signal in the corporate rooms (the check reads one on every
// placed one), so its collected gap is closed there.
func corporateTierGaps() map[devseed.Tier]map[string]devseed.TierGap {
	out := map[devseed.Tier]map[string]devseed.TierGap{}
	for tier, gaps := range devseed.TierGaps {
		out[tier] = map[string]devseed.TierGap{}
		for k, g := range gaps {
			out[tier][k] = g
		}
	}
	out[devseed.TierCollected]["scheduling-service"] = devseed.TierGap{Issue: "#1515"}
	delete(out[devseed.TierCollected], "lyra-gn-12")
	return out
}

// The learner's lab on a real daemon (#2932): corporate at the learner's 20
// systems with its scene, kept, the one world the dev fleet's lab becomes. It
// runs every collection method healthy (#2859 by construction), holds every
// component and system to its tiers, raises only true alarms, lifts a seeded
// fault, keeps what a learner adds through a re-run, and --fresh starts over.
func TestIntegrationLabOnARealDaemon(t *testing.T) {
	if os.Getenv("OMNIGLASS_LAB_TEST") != "1" {
		t.Skip("the lab's integration test runs through make test-lab (it needs the image make builds)")
	}
	ctx := context.Background()
	home, _ := os.UserHomeDir()
	daemon, err := ResolveDaemon(Env{Getenv: os.Getenv, ReadFile: os.ReadFile, Home: home, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewDockerEngine(daemon.Host)
	if err != nil {
		t.Fatal(err)
	}
	choice := labTestChoice(t, ctx, eng)
	host, _ := os.Hostname()
	project := fmt.Sprintf("omniglass-lab-it-%d", os.Getpid())
	t.Cleanup(func() {
		var out bytes.Buffer
		r := runner(eng, &out, host)
		r.TearDown(Spec{Project: project, Network: project + "_default"})
		vols, _ := eng.Volumes(context.Background(), ProjectLabels(project))
		for _, v := range vols {
			_ = eng.RemoveVolume(context.Background(), v.Name)
		}
	})
	// owner is this process, or (for another pid or a start it never had) a
	// previous one: the pid of a process that is gone, or a pid that a
	// different process now holds.
	owner := func(pid int, start string) Owner {
		return Owner{Host: host, PID: pid, PIDNS: CurrentPIDNS(), Start: start}
	}
	self := CurrentOwner(host).Start
	base := corporateLabConfig(t, 20)
	cfg := func(pid int, start string) Config {
		c := base
		c.Project, c.Listen, c.Port, c.Options.Image, c.Owner = project, DefaultListen, 0, choice.Ref, owner(pid, start)
		c.Image = choice
		return c
	}
	up := func(c Config) (*Lab, string) {
		t.Helper()
		var out bytes.Buffer
		start := time.Now()
		l, err := runner(eng, &out, host).Run(ctx, c)
		if err != nil {
			t.Fatalf("the lab did not come up: %v\n%s", err, out.String())
		}
		t.Logf("lab up in %s:\n%s", time.Since(start).Round(time.Second), out.String())
		if l.Pending != "" {
			t.Fatalf("the lab came up with work pending: %s", l.Pending)
		}
		return l, out.String()
	}

	lab, _ := up(cfg(os.Getpid(), self))
	client, err := runner(eng, io.Discard, host).signIn(ctx, lab.BaseURL, false, LoginUser, LoginPassword)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("compose sees one project of db, server and an outpost per site", func(t *testing.T) {
		if _, err := exec.LookPath("docker"); err != nil {
			t.Skip("no docker CLI to ask compose")
		}
		out, err := exec.Command("docker", "compose", "-p", project, "ps", "--format", "{{.Service}}").CombinedOutput()
		if err != nil {
			t.Fatalf("docker compose ps: %v\n%s", err, out)
		}
		got := strings.Fields(string(out))
		for _, want := range []string{"db", "server", OutpostName} {
			if !strings.Contains(" "+strings.Join(got, " ")+" ", " "+want+" ") {
				t.Errorf("docker compose -p %s ps lists %v, want %s among them", project, got, want)
			}
		}
		ls, _ := exec.Command("docker", "compose", "ls").CombinedOutput()
		if !strings.Contains(string(ls), project) {
			t.Errorf("docker compose ls does not list %s:\n%s", project, ls)
		}
		logs, _ := exec.Command("docker", "compose", "-p", project, "logs", "server").CombinedOutput()
		if !strings.Contains(string(logs), "http api listening") {
			t.Errorf("docker compose logs server lacks the server's log:\n%s", logs)
		}
	})

	t.Run("one published port, on loopback, and NET_ADMIN on the outpost alone", func(t *testing.T) {
		published := 0
		for _, svc := range []string{"db", "server", OutpostName} {
			st, err := eng.Inspect(ctx, lab.ID(svc))
			if err != nil {
				t.Fatal(err)
			}
			for port, addr := range st.Published {
				published++
				if svc != "server" || port != consolePort || !strings.HasPrefix(addr, "127.0.0.1:") {
					t.Errorf("%s publishes %d on %s, want only the server's console on 127.0.0.1", svc, port, addr)
				}
			}
			hasNetAdmin := strings.Contains(strings.Join(st.CapAdd, ","), "NET_ADMIN")
			if hasNetAdmin != (svc == OutpostName) {
				t.Errorf("%s caps %v: NET_ADMIN belongs to the outpost alone", svc, st.CapAdd)
			}
		}
		if published != 1 {
			t.Errorf("%d published ports across the lab, want exactly 1", published)
		}
	})

	// #1892: Docker enforces the outpost's caps, and the outpost reads them from
	// its cgroup to size its lane pool to the one figure a capped outpost gets.
	t.Run("the outpost runs capped and sizes its lanes to the cap", func(t *testing.T) {
		logs, err := eng.Logs(ctx, lab.ID(OutpostName), 0)
		if err != nil {
			t.Fatalf("outpost logs: %v\n%s", err, logs)
		}
		var line string
		for l := range strings.Lines(logs) {
			if strings.Contains(l, `msg="lane workers"`) {
				line = l
				break
			}
		}
		hq := base.SiteOutposts[0]
		for _, want := range []string{fmt.Sprintf("cpu.max=%g,", OutpostCPULimit(hq.Components)), fmt.Sprintf("memory.max=%dMiB", OutpostMemoryLimit(hq.Components)>>20)} {
			if !strings.Contains(line, want) {
				t.Errorf("outpost lane log %q lacks %s", line, want)
			}
		}
	})

	t.Run("the server says it is a lab", func(t *testing.T) {
		var st struct {
			Lab bool `json:"lab"`
		}
		if err := getJSON(ctx, client, lab.BaseURL+"/api/v1/auth/status", &st); err != nil || !st.Lab {
			t.Fatalf("auth/status lab = %v (%v), want true", st.Lab, err)
		}
	})

	// Every built collection method runs healthy (#1370): after the
	// warm-up (a simulated service's first webhook post can take two
	// minutes), each driver and transport is up on a component that is no
	// planted fault, a driver with values of its own landed, and a system
	// holds the booking service's push.
	t.Run("every collection method runs healthy on both tiers", func(t *testing.T) {
		deadline := time.Now().Add(4 * time.Minute)
		for {
			missing, err := methodsExercised(ctx, client, lab.BaseURL, cfg(os.Getpid(), self).PlantedFaults)
			if err == nil && len(missing) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after the warm-up, not exercised: %v (%v)", missing, err)
			}
			time.Sleep(10 * time.Second)
		}
	})

	// The floor for the lab's DSPs (#1493, until #1371 holds it for every
	// component): each placed Polaris DSP 16 carries a collected program mute
	// and level beyond identity and uptime.
	t.Run("every Polaris DSP 16 carries its mute and level", func(t *testing.T) {
		deadline := time.Now().Add(4 * time.Minute)
		for {
			missing, err := dspFloor(ctx, client, lab.BaseURL)
			if err == nil && len(missing) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after the warm-up, the DSPs lack: %v (%v)", missing, err)
			}
			time.Sleep(10 * time.Second)
		}
	})

	// The class-signal floor for the Newtron touch panels (#1494, #1266): every
	// placed panel carries a collected value of its class beyond video-input,
	// identity and uptime, until #1371 holds the floor for every class.
	t.Run("every touch panel carries a class signal beyond its input", func(t *testing.T) {
		deadline := time.Now().Add(4 * time.Minute)
		for {
			missing, err := classFloor(ctx, client, lab.BaseURL)
			if err == nil && len(missing) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after the warm-up, no class signal from: %v (%v)", missing, err)
			}
			time.Sleep(10 * time.Second)
		}
	})

	// The component-level floor for the displays (#1372), stated here until
	// the live check of #1371 holds it: every placed Boreal Edge display
	// carries its power and its input from its driver.
	t.Run("every placed display carries its power and input", func(t *testing.T) {
		deadline := time.Now().Add(4 * time.Minute)
		for {
			missing, err := displayFloor(ctx, client, lab.BaseURL)
			if err == nil && len(missing) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after the warm-up, below the display floor: %v (%v)", missing, err)
			}
			time.Sleep(10 * time.Second)
		}
	})

	// The lab-level proof of #1266's outcome (#1371): after the warm-up, every
	// component carries its full built-in data and a collected class signal,
	// and every system a value of its own, bar the gaps devseed.TierGaps
	// lists. The same check (internal/labcheck) is what the scale lab runs.
	t.Run("every component and system carries its data, tier by tier", func(t *testing.T) {
		deadline := time.Now().Add(4 * time.Minute)
		for {
			findings, err := labcheck.Check(ctx, client, lab.BaseURL, corporateTierGaps(), cfg(os.Getpid(), self).PlantedFaults)
			if err == nil && len(findings) == 0 {
				return
			}
			if time.Now().After(deadline) {
				var lines []string
				for _, f := range findings {
					lines = append(lines, f.String())
				}
				t.Fatalf("after the warm-up, the lab falls short (%v):\n%s", err, strings.Join(lines, "\n"))
			}
			time.Sleep(10 * time.Second)
		}
	})

	// Every open alarm on the lab is true (#2434): the dev fleet hand-raises
	// none, so each was raised by a rule from a cause the simulator holds,
	// carries its triggering event and agrees with its component's page.
	t.Run("every open alarm is true", func(t *testing.T) {
		deadline := time.Now().Add(2 * time.Minute)
		for {
			bad, err := untrueAlarms(ctx, client, lab.BaseURL)
			if err == nil && len(bad) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("open alarms that are not true: %v (%v)", bad, err)
			}
			time.Sleep(5 * time.Second)
		}
	})

	// Lifting a seeded fault on the Simulation page (its PUT) clears the
	// alarm through the rule, with no hand on the alarm; setting it again
	// puts the lab back as it was.
	t.Run("lifting a seeded fault clears its alarm", func(t *testing.T) {
		impaired, err := impairedComponents(ctx, client, lab.BaseURL)
		if err != nil {
			t.Fatal(err)
		}
		alarms, err := openLabAlarms(ctx, client, lab.BaseURL)
		if err != nil {
			t.Fatal(err)
		}
		var target labAlarm
		for _, a := range alarms {
			if impaired[a.ComponentID] && a.Rule == "response-slow" {
				target = a
			}
		}
		if target.ID == "" {
			t.Fatal("no seeded slow-response alarm to lift")
		}
		var was map[string]any
		if err := getJSON(ctx, client, lab.BaseURL+"/api/v1/components/"+target.ComponentID+"/impairment", &was); err != nil {
			t.Fatal(err)
		}
		delete(was, "$schema")
		restore, _ := json.Marshal(was)
		put(t, client, lab.BaseURL+"/api/v1/components/"+target.ComponentID+"/impairment", `{}`)
		waitUntil(t, 2*time.Minute, "the lifted fault's alarm to clear", func() bool {
			open, err := openLabAlarms(ctx, client, lab.BaseURL)
			if err != nil {
				return false
			}
			for _, a := range open {
				if a.ID == target.ID {
					return false
				}
			}
			return true
		})
		put(t, client, lab.BaseURL+"/api/v1/components/"+target.ComponentID+"/impairment", string(restore))
	})

	// An impairment set through the API takes a simulated component's
	// reachability down in the lab; an empty one brings it back.
	t.Run("an unplugged component goes down and comes back", func(t *testing.T) {
		var sim struct {
			Devices []struct {
				ComponentID string `json:"component_id"`
				Status      string `json:"status"`
			} `json:"devices"`
		}
		if err := getJSON(ctx, client, lab.BaseURL+"/api/v1/outposts/"+OutpostName+"/simulation", &sim); err != nil {
			t.Fatal(err)
		}
		var target string
		for _, d := range sim.Devices {
			if d.Status == "running" && verdicts(t, client, lab.BaseURL, d.ComponentID) == "up" {
				target = d.ComponentID
				break
			}
		}
		if target == "" {
			t.Fatal("no simulated component reads up to unplug")
		}
		put(t, client, lab.BaseURL+"/api/v1/components/"+target+"/impairment", `{"unplugged":true}`)
		waitUntil(t, 60*time.Second, "the unplugged component to read down", func() bool {
			return verdicts(t, client, lab.BaseURL, target) == "down"
		})
		put(t, client, lab.BaseURL+"/api/v1/components/"+target+"/impairment", `{}`)
		waitUntil(t, 60*time.Second, "the replugged component to read up", func() bool {
			return verdicts(t, client, lab.BaseURL, target) == "up"
		})
	})

	// A component the learner adds survives a stop and a re-run.
	post(t, client, lab.BaseURL+"/api/v1/components", `{"name":"lab-it-added","product":"generic-device"}`)

	var out bytes.Buffer
	runner(eng, &out, host).TearDown(lab.Spec)
	if cs, _ := eng.Containers(ctx, ProjectLabels(project)); len(cs) != 0 {
		t.Fatalf("after teardown %d containers remain", len(cs))
	}
	if ns, _ := eng.Networks(ctx, ProjectLabels(project)); len(ns) != 0 {
		t.Fatalf("after teardown %d networks remain", len(ns))
	}
	if vs, _ := eng.Volumes(ctx, ProjectLabels(project)); len(vs) != 2 {
		t.Fatalf("after teardown %d volumes remain, want both kept", len(vs))
	}

	// A lab killed too hard to tear down: its owner is a process that is
	// gone. The next run reaps it and comes up, keeping the estate, and its
	// secrets still decrypt (the SNMP endpoints read up through them).
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	up(cfg(gone.Process.Pid, "1"))
	// And one whose owner's pid is held by another process now (this one,
	// at a different start): the pid alone would call it alive and refuse.
	up(cfg(os.Getpid(), "1"))
	lab, outText := up(cfg(os.Getpid(), self))
	if !strings.Contains(outText, "cleanup") {
		t.Fatalf("the second run did not reap the killed one:\n%s", outText)
	}
	client, err = runner(eng, io.Discard, host).signIn(ctx, lab.BaseURL, false, LoginUser, LoginPassword)
	if err != nil {
		t.Fatal(err)
	}
	if code := status(t, client, lab.BaseURL+"/api/v1/components/lab-it-added"); code != http.StatusOK {
		t.Fatalf("the added component after a re-run: %d, want it kept", code)
	}
	runner(eng, &out, host).TearDown(lab.Spec)

	// --fresh starts from the seed: the added component is gone.
	fresh := cfg(os.Getpid(), self)
	fresh.Fresh = true
	lab, _ = up(fresh)
	client, err = runner(eng, io.Discard, host).signIn(ctx, lab.BaseURL, false, LoginUser, LoginPassword)
	if err != nil {
		t.Fatal(err)
	}
	if code := status(t, client, lab.BaseURL+"/api/v1/components/lab-it-added"); code != http.StatusNotFound {
		t.Fatalf("the added component after --fresh: %d, want it gone", code)
	}
}

func runner(eng Engine, out io.Writer, host string) *Runner {
	return &Runner{Engine: eng, Out: out, Host: host, Alive: ProcessAlive, PIDNS: CurrentPIDNS(), PortFree: PortFree,
		HTTP: &http.Client{Timeout: 10 * time.Second}, Poll: time.Second, ReadyTimeout: 4 * time.Minute}
}

// verdicts reads a component's endpoints: "up" when every dialed endpoint
// reads up, "down" when every one reads down, else "mixed".
func verdicts(t *testing.T, c *http.Client, base, id string) string {
	t.Helper()
	var r struct {
		Endpoints []struct {
			Verdict *struct {
				Value string `json:"value"`
			} `json:"reachability"`
		} `json:"endpoints"`
	}
	if err := getJSON(context.Background(), c, base+"/api/v1/components/"+id+"/reachability", &r); err != nil {
		return ""
	}
	seen := map[string]int{}
	n := 0
	for _, e := range r.Endpoints {
		if e.Verdict == nil {
			continue
		}
		n++
		seen[e.Verdict.Value]++
	}
	switch {
	case n > 0 && seen["up"] == n:
		return "up"
	case n > 0 && seen["down"] == n:
		return "down"
	}
	return "mixed"
}

func send(t *testing.T, c *http.Client, method, url, body string) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 && method != http.MethodGet {
		t.Fatalf("%s %s: %s %s", method, url, resp.Status, b)
	}
	_ = json.Valid(b)
	return resp.StatusCode
}

func put(t *testing.T, c *http.Client, url, body string)  { send(t, c, http.MethodPut, url, body) }
func post(t *testing.T, c *http.Client, url, body string) { send(t, c, http.MethodPost, url, body) }
func status(t *testing.T, c *http.Client, url string) int { return send(t, c, http.MethodGet, url, "") }

func waitUntil(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func tokenHash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// A throwaway lab held for a process (the demo pipeline's way, #1197): once
// ready it writes the ready file, whose token reaches the API; once the
// process is gone it tears itself down, its volumes with it.
func TestIntegrationThrowawayLabHeldForAProcess(t *testing.T) {
	if os.Getenv("OMNIGLASS_LAB_TEST") != "1" {
		t.Skip("the lab's integration test runs through make test-lab (it needs the image make builds)")
	}
	ctx := context.Background()
	home, _ := os.UserHomeDir()
	daemon, err := ResolveDaemon(Env{Getenv: os.Getenv, ReadFile: os.ReadFile, Home: home, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewDockerEngine(daemon.Host)
	if err != nil {
		t.Fatal(err)
	}
	choice := labTestChoice(t, ctx, eng)
	host, _ := os.Hostname()
	project := fmt.Sprintf("omniglass-lab-it-throwaway-%d", os.Getpid())
	t.Cleanup(func() {
		r := runner(eng, io.Discard, host)
		r.TearDown(Spec{Project: project, Network: project + "_default"})
		vols, _ := eng.Volumes(context.Background(), ProjectLabels(project))
		for _, v := range vols {
			_ = eng.RemoveVolume(context.Background(), v.Name)
		}
	})
	holder := exec.Command("sleep", "600")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	file := t.TempDir() + "/lab.env"
	cfg := Config{
		Options: Options{Project: project, Listen: DefaultListen, Port: 0, Image: choice.Ref, Scenario: "empty",
			OutpostToken: "lab-it-outpost-token", OutpostTokenHash: tokenHash("lab-it-outpost-token"),
			Owner: CurrentOwner(host), Ephemeral: true},
		Image: choice, Hold: true, ReadyFile: file, WhilePID: holder.Process.Pid,
	}
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { _, err := runner(eng, &out, host).Run(ctx, cfg); done <- err }()
	waitUntil(t, 4*time.Minute, "the ready file", func() bool { _, err := os.Stat(file); return err == nil })
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		vars[k] = strings.Trim(v, "'")
	}
	req, _ := http.NewRequest(http.MethodGet, vars["LAB_HOST_URL"]+"/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+vars["LAB_TOKEN"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the ready file's token on /auth/me: %s, want 200", resp.Status)
	}
	if vols, _ := eng.Volumes(ctx, ProjectLabels(project)); len(vols) != 2 {
		t.Fatalf("a held throwaway lab has %d volumes, want 2", len(vols))
	}

	_ = holder.Process.Kill()
	_ = holder.Wait()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
	case <-time.After(2 * time.Minute):
		t.Fatalf("the lab kept holding after its process was gone:\n%s", out.String())
	}
	cs, _ := eng.Containers(ctx, ProjectLabels(project))
	ns, _ := eng.Networks(ctx, ProjectLabels(project))
	vs, _ := eng.Volumes(ctx, ProjectLabels(project))
	if len(cs)+len(ns)+len(vs) != 0 {
		t.Fatalf("after its process went: %d containers, %d networks, %d volumes remain, want none\n%s", len(cs), len(ns), len(vs), out.String())
	}
}

// Another checkout's make re-points the shared omniglass:dev tag to its own
// build (#1422). A lab run by this binary, which selects the tag keyed to its
// own build id, still comes up on its own build: no "built from another
// tree" refusal, and the server and the outpost both run this build's image.
func TestIntegrationLabRunsItsOwnBuildWhileTheSharedTagMovesOn(t *testing.T) {
	if os.Getenv("OMNIGLASS_LAB_TEST") != "1" {
		t.Skip("the lab's integration test runs through make test-lab (it needs the image make builds)")
	}
	build := labTestBuild()
	if build == "" || os.Getenv("OMNIGLASS_LAB_IMAGE") != "" {
		t.Skip("this test needs the build-keyed image make test-lab builds, not a private tag")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker CLI to tag an image")
	}
	ctx := context.Background()
	home, _ := os.UserHomeDir()
	daemon, err := ResolveDaemon(Env{Getenv: os.Getenv, ReadFile: os.ReadFile, Home: home, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewDockerEngine(daemon.Host)
	if err != nil {
		t.Fatal(err)
	}
	docker := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+daemon.Host)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	choice, err := SelectImage(build, "", "")
	if err != nil {
		t.Fatal(err)
	}
	own, found, err := eng.InspectImage(ctx, choice.Ref)
	if err != nil || !found || own.Labels[VersionLabel] != build {
		t.Fatalf("the image %s (run make first): found %v, %v, labels %v", choice.Ref, found, err, own.Labels)
	}

	// Another build takes omniglass:dev: same layers, another version label.
	// The tag's present image is held under a tag of its own meanwhile (an ID
	// does not survive losing its last tag on every image store), and put
	// back after.
	_, hadShared, err := eng.InspectImage(ctx, DevImage)
	if err != nil {
		t.Fatal(err)
	}
	held := fmt.Sprintf("omniglass:held-%d", os.Getpid())
	if hadShared {
		docker("", "tag", DevImage, held)
	}
	foreign := fmt.Sprintf("another-checkout-%d", os.Getpid())
	t.Cleanup(func() {
		if hadShared {
			docker("", "tag", held, DevImage)
			docker("", "rmi", held)
		} else {
			docker("", "rmi", DevImage)
		}
	})
	docker(fmt.Sprintf("FROM %s\nLABEL %s=%s\n", choice.Ref, VersionLabel, foreign), "build", "-t", DevImage, "-")
	if moved, _, _ := eng.InspectImage(ctx, DevImage); moved.Labels[VersionLabel] != foreign {
		t.Fatalf("omniglass:dev carries %q, want the other checkout's %q", moved.Labels[VersionLabel], foreign)
	}

	host, _ := os.Hostname()
	project := fmt.Sprintf("omniglass-lab-it-own-%d", os.Getpid())
	t.Cleanup(func() {
		r := runner(eng, io.Discard, host)
		r.TearDown(Spec{Project: project, Network: project + "_default"})
		vols, _ := eng.Volumes(context.Background(), ProjectLabels(project))
		for _, v := range vols {
			_ = eng.RemoveVolume(context.Background(), v.Name)
		}
	})
	var out bytes.Buffer
	l, err := runner(eng, &out, host).Run(ctx, Config{
		Options: Options{Project: project, Listen: DefaultListen, Port: 0, Image: choice.Ref, Scenario: "empty",
			OutpostToken: "lab-it-outpost-token", OutpostTokenHash: tokenHash("lab-it-outpost-token"), Ephemeral: true,
			Owner: Owner{Host: host, PID: os.Getpid(), PIDNS: CurrentPIDNS()}},
		Image:         choice,
		PlantedFaults: []string{"Panel SNMP", "Panel SSH", "Panel console"},
	})
	if err != nil {
		t.Fatalf("the lab did not come up on its own build while omniglass:dev was another's: %v\n%s", err, out.String())
	}
	if !l.OutpostRunning {
		t.Fatalf("the lab has no outpost running:\n%s", out.String())
	}
	for _, svc := range []Service{l.Spec.Server, l.Spec.Outpost} {
		if got := docker("", "inspect", "-f", "{{.Image}}", svc.Container); got != own.ID {
			t.Errorf("the %s container runs image %s, want this build's %s", svc.Name, got, own.ID)
		}
	}
}
