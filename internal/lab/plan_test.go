package lab

import (
	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/simoutpost"
	"time"

	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func testOptions() Options {
	return Options{Image: "omniglass:dev", Port: DefaultPort, Scenario: "empty", OutpostToken: "tok", OutpostTokenHash: "abc",
		Owner: Owner{Host: "box", PID: 42, Start: "t42"}}
}

func TestPlanDefaults(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != DefaultProject || s.Network != "omniglass-lab_default" {
		t.Fatalf("project %q network %q, want the default project and its network", s.Project, s.Network)
	}
	var names []string
	for _, svc := range s.Services() {
		names = append(names, svc.Name)
	}
	if !slices.Equal(names, []string{"db", "seed", "server", "outpost"}) {
		t.Fatalf("services %v, want db, seed, server, outpost in start order", names)
	}
	if s.DB.Image != PostgresImage || s.Server.Image != "omniglass:dev" || s.Outpost.Image != "omniglass:dev" {
		t.Fatalf("images db=%s server=%s outpost=%s", s.DB.Image, s.Server.Image, s.Outpost.Image)
	}
}

// Exactly one port is published, the console, on loopback by default.
func TestPlanPublishesOnlyTheConsoleOnLoopback(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	var published []string
	for _, svc := range s.Services() {
		if svc.Publish != nil {
			published = append(published, svc.Name)
		}
	}
	if !slices.Equal(published, []string{"server"}) {
		t.Fatalf("published services %v, want only the server", published)
	}
	if p := s.Server.Publish; p.HostIP != "127.0.0.1" || p.HostPort != 8080 || p.ContainerPort != 8080 {
		t.Fatalf("publish %+v, want 127.0.0.1:8080 -> 8080", *p)
	}
}

func TestPlanListenAndPort(t *testing.T) {
	o := testOptions()
	o.Listen, o.Port = "0.0.0.0", 0
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Server.Publish; p.HostIP != "0.0.0.0" || p.HostPort != 0 {
		t.Fatalf("publish %+v, want 0.0.0.0 with a Docker-picked port", *p)
	}
	o.Listen = "not-an-ip"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--listen") {
		t.Fatalf("a bad --listen: %v, want a refusal naming --listen", err)
	}
	o.Listen, o.Port = "", 70000
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--port") {
		t.Fatalf("a bad --port: %v, want a refusal naming --port", err)
	}
}

// The outpost and its simulator share a network namespace, and the outpost
// opens a socket for each udp endpoint on whatever free port the kernel picks,
// on every address. Picked before the simulator starts, a simulated
// component's own port stops every component that serves it from starting, for
// as long as the outpost runs (#3414). So each outpost keeps the kernel off
// every port a simulated component serves that it could pick.
func TestPlanKeepsTheSimulatedPortsFromBeingPicked(t *testing.T) {
	cat, err := component.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	served := map[int]string{}
	for _, d := range cat.Definitions() {
		for _, f := range d.Surfaces() {
			if f.Port >= 1024 {
				served[f.Port] = d.ID()
			}
		}
	}
	if served[51327] == "" {
		t.Fatalf("the simulated ports %v lack the touch panel's 51327, so this test reads the catalog wrong", served)
	}
	sites := testOptions()
	sites.Scenario, sites.Systems = "corporate", 20
	sites.SiteOutposts = []SiteOutpost{{Name: "edge-hq", Token: "a", TokenHash: "b", Components: 1}, {Name: "edge-two", Token: "c", TokenHash: "d", Components: 1}}
	for name, o := range map[string]Options{"one outpost": testOptions(), "an outpost per site": sites} {
		s, err := Plan(o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		outposts := s.Outposts
		if len(outposts) == 0 {
			outposts = []Service{s.Outpost}
		}
		for _, n := range outposts {
			reserved := strings.Split(n.Sysctls["net.ipv4.ip_local_reserved_ports"], ",")
			for port, family := range served {
				if !slices.Contains(reserved, strconv.Itoa(port)) {
					t.Errorf("%s: %s reserves %v, want %s's port %d among them", name, n.Name, reserved, family, port)
				}
			}
		}
	}
}

// NET_ADMIN is held by the outpost alone, as root inside its own container, with
// the ping sysctl; the server and the database hold no added capability.
func TestPlanPrivilegeSitsOnTheOutpostOnly(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range s.Services() {
		if svc.Name == "outpost" {
			continue
		}
		if len(svc.CapAdd) != 0 || svc.User != "" || len(svc.Sysctls) != 0 {
			t.Errorf("%s: caps %v user %q sysctls %v, want none", svc.Name, svc.CapAdd, svc.User, svc.Sysctls)
		}
	}
	n := s.Outpost
	if !slices.Equal(n.CapAdd, []string{"NET_ADMIN"}) || n.User != "0:0" {
		t.Fatalf("outpost caps %v user %q", n.CapAdd, n.User)
	}
	// The range admits root (the outpost's user) and distroless nonroot (65532),
	// and stays inside the 65537 groups a standard rootless Docker maps
	// (/etc/subgid's 65536 plus the user's own): a group outside the mapping
	// makes the kernel refuse the write and the outpost never starts (#1506).
	var low, high int
	if _, err := fmt.Sscanf(n.Sysctls["net.ipv4.ping_group_range"], "%d %d", &low, &high); err != nil {
		t.Fatalf("outpost sysctls %v: %v", n.Sysctls, err)
	}
	if low != 0 || high < 65532 || high > 65536 {
		t.Fatalf("ping_group_range %d %d, want 0 through at least 65532 and at most 65536", low, high)
	}
	if !slices.Contains(n.Cmd, "--simulate") || !slices.Contains(n.Cmd, "--impairments") {
		t.Fatalf("outpost cmd %v, want outpost run --simulate --impairments", n.Cmd)
	}
}

// Every resource carries the compose project labels and the lab's owner
// labels, so compose sees one project and the reaper can find the owner.
func TestPlanLabelsEveryResource(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, l map[string]string) {
		t.Helper()
		for k, want := range map[string]string{
			LabelComposeProject: "omniglass-lab", LabelLab: "omniglass-lab", LabelLabHost: "box", LabelLabPID: "42",
			LabelLabPIDStart: "t42",
		} {
			if l[k] != want {
				t.Errorf("%s: label %s = %q, want %q", what, k, l[k], want)
			}
		}
	}
	check("network", s.NetworkLabels)
	for _, v := range s.Volumes {
		check("volume "+v.Name, v.Labels)
	}
	for _, svc := range s.Services() {
		check(svc.Name, svc.Labels)
		if svc.Labels[LabelComposeHash] == "" {
			t.Errorf("%s: no compose config hash, so compose would not list it", svc.Name)
		}
		if _, ok := svc.Labels[LabelComposeFiles]; !ok {
			t.Errorf("%s: no compose config-files label, so compose warns on every command", svc.Name)
		}
		if svc.Labels[LabelComposeService] != svc.Name {
			t.Errorf("%s: compose service label %q", svc.Name, svc.Labels[LabelComposeService])
		}
		wantOneOff := "False"
		if svc.Name == "seed" {
			wantOneOff = "True"
		}
		if svc.Labels[LabelComposeOneOff] != wantOneOff {
			t.Errorf("%s: oneoff %q, want %q", svc.Name, svc.Labels[LabelComposeOneOff], wantOneOff)
		}
	}
}

// The outpost runs with a token minted for this run, and the seed gets only its
// hash, so the database never holds a usable outpost secret from the lab.
func TestPlanOutpostTokenFlow(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Outpost.Env, "OMNIGLASS_OUTPOST_TOKEN=tok") {
		t.Fatalf("outpost env %v, want the run's token", s.Outpost.Env)
	}
	for _, e := range s.Seed.Env {
		if strings.Contains(e, "=tok") {
			t.Fatalf("the seed sees the plaintext token: %s", e)
		}
	}
	if !slices.Contains(s.Seed.Env, "OMNIGLASS_LAB_OUTPOST_TOKEN_HASH=abc") {
		t.Fatalf("seed env %v, want the token's hash", s.Seed.Env)
	}
}

// A declared pusher's token (#1743) flows as an outpost's does: minted per run,
// the emulator on the pusher's outpost holds the plaintext, and the seed gets
// only its hash and its non-secret prefix, to set the pusher's credential.
// The token is in no other service's env and not in a config hash.
func TestPlanPusherTokenFlow(t *testing.T) {
	o := testOptions()
	o.Pushers = []Pusher{{Name: "sim-bookings", Profile: "bookings", Outpost: OutpostName,
		Token: "bk_0a0b0c0d_secret", TokenHash: "pushhash", TokenPrefix: "0a0b0c0d"}}
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if want := simoutpost.PushersEnv + "=sim-bookings=bookings:bk_0a0b0c0d_secret"; !slices.Contains(s.Outpost.Env, want) {
		t.Fatalf("outpost env %v, want %s", s.Outpost.Env, want)
	}
	if want := PusherTokensEnv + "=sim-bookings=pushhash:0a0b0c0d"; !slices.Contains(s.Seed.Env, want) {
		t.Fatalf("seed env %v, want %s", s.Seed.Env, want)
	}
	for _, svc := range []Service{s.DB, s.Seed, s.Server} {
		for _, e := range svc.Env {
			if strings.Contains(e, "secret") {
				t.Fatalf("%s sees the plaintext push token: %s", svc.Name, e)
			}
		}
	}
	if h := configHash(s.Outpost); strings.Contains(h, "secret") {
		t.Fatal("the outpost's config hash carries the token")
	}
}

// A scale lab's pushers (#1743) each ride their own site's outpost: every site
// outpost's emulator holds the plaintext of its site's pushers and no other's,
// and the one seed gets every pusher's hash and prefix.
func TestPlanScaleLabGivesEachSiteOutpostItsOwnPushers(t *testing.T) {
	o := scaleOptions()
	o.Pushers = []Pusher{
		{Name: "hq-booking-1", Profile: "bookings", Outpost: "edge-hq", Token: "bk_1_hq", TokenHash: "hhq", TokenPrefix: "p1"},
		{Name: "branch-01-booking-1", Profile: "bookings", Outpost: "edge-branch-01", Token: "bk_2_br", TokenHash: "hbr", TokenPrefix: "p2"},
	}
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"edge-hq":          simoutpost.PushersEnv + "=hq-booking-1=bookings:bk_1_hq",
		"edge-regional-01": "",
		"edge-branch-01":   simoutpost.PushersEnv + "=branch-01-booking-1=bookings:bk_2_br",
	}
	for _, n := range s.Outposts {
		var got string
		for _, e := range n.Env {
			if strings.HasPrefix(e, simoutpost.PushersEnv+"=") && e != simoutpost.PushersEnv+"=" {
				got = e
			}
		}
		if got != want[n.Name] {
			t.Errorf("outpost %s carries pushers %q, want %q", n.Name, got, want[n.Name])
		}
	}
	if w := PusherTokensEnv + "=hq-booking-1=hhq:p1,branch-01-booking-1=hbr:p2"; !slices.Contains(s.Seed.Env, w) {
		t.Errorf("scale seed env %v, want %s", s.Seed.Env, w)
	}
	for _, e := range s.Seed.Env {
		if strings.Contains(e, "bk_") {
			t.Errorf("the scale seed sees a plaintext push token: %s", e)
		}
	}
}

// A pusher planned onto an outpost the lab does not run would never push, so the
// plan refuses it rather than seed a user nothing holds.
func TestPlanRefusesAPusherOnNoOutpost(t *testing.T) {
	o := scaleOptions()
	o.Pushers = []Pusher{{Name: "x-booking-1", Profile: "bookings", Outpost: "edge-nowhere", Token: "t", TokenHash: "h", TokenPrefix: "p"}}
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "edge-nowhere") {
		t.Fatalf("plan with a pusher on no outpost: %v, want refused naming the outpost", err)
	}
}

// The seed's pusher token hashes round-trip, and a malformed list is refused.
func TestPusherTokensRoundTrip(t *testing.T) {
	ps := []Pusher{{Name: "a", TokenHash: "h1", TokenPrefix: "p1"}, {Name: "b", TokenHash: "h2", TokenPrefix: "p2"}}
	got, err := ParsePusherTokens(FormatPusherTokens(ps))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["a"] != (PusherToken{Hash: "h1", Prefix: "p1"}) || got["b"] != (PusherToken{Hash: "h2", Prefix: "p2"}) {
		t.Fatalf("round trip = %v", got)
	}
	if got, err := ParsePusherTokens(""); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v; want none", got, err)
	}
	for _, bad := range []string{"a", "a=h1", "=h:p", "a=:p", "a=h:", "a=h:p,a=h:p"} {
		if _, err := ParsePusherTokens(bad); err == nil {
			t.Errorf("ParsePusherTokens(%q) took it, want refused", bad)
		}
	}
}

// The database and the data directory are named volumes kept across runs;
// the server and the seed share the data directory, so the key the seed's
// secrets are sealed with is the one the server opens them with.
func TestPlanVolumes(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Volumes) != 2 || s.Volumes[0].Name != "omniglass-lab_db" || s.Volumes[1].Name != "omniglass-lab_data" {
		t.Fatalf("volumes %+v", s.Volumes)
	}
	if s.Seed.Mounts[0] != s.Server.Mounts[0] {
		t.Fatalf("seed mounts %v, server mounts %v: want the one data volume at one path", s.Seed.Mounts, s.Server.Mounts)
	}
}

// A learner's lab probes every 10s (#1273): it checks in every 2s so a change
// in the console shows within seconds, but it may run for days, and a probe
// on every check-in writes most of its rows. A script's throwaway lab probes
// every 2s: it lives for minutes, and a walkthrough that waits on a probe's
// verdict is recorded against a budget. Since #1634 a probe runs on the outpost's
// own timer, never the check-in, so every lab names its interval.
func TestPlanProbesALearnersLabEvery10s(t *testing.T) {
	flag := func(cmd []string, name string) string {
		i := slices.Index(cmd, name)
		if i < 0 || i+1 >= len(cmd) {
			return ""
		}
		return cmd[i+1]
	}
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if got := flag(s.Outpost.Cmd, "--probe-every"); got != "10s" {
		t.Fatalf("a learner's lab: --probe-every %q in %v, want 10s", got, s.Outpost.Cmd)
	}
	if got := flag(s.Outpost.Cmd, "--heartbeat"); got != "2s" {
		t.Fatalf("a learner's lab: --heartbeat %q, want 2s", got)
	}
	o := testOptions()
	o.Project, o.Ephemeral = "demo-1", true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if got := flag(s.Outpost.Cmd, "--probe-every"); got != "2s" {
		t.Fatalf("a throwaway lab: --probe-every %q in %v, want 2s", got, s.Outpost.Cmd)
	}
	if got := flag(s.Outpost.Cmd, "--heartbeat"); got != "2s" {
		t.Fatalf("a throwaway lab: --heartbeat %q, want 2s", got)
	}
}

// A lab with no outpost (#1267) is a throwaway lab whose seed is told so: it
// lays the fleet down unwired and enrolls nothing, so no outpost runs. A
// learner's lab is refused one, and a lab without the option seeds as ever.
func TestPlanNoOutpost(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--no-outpost") {
		t.Fatalf("a lab with its outpost: the seed runs %v, want no --no-outpost", s.Seed.Cmd)
	}
	o := testOptions()
	o.NoOutpost = true
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("a learner's lab with no outpost: %v, want a refusal naming --ephemeral", err)
	}
	o.Project, o.Ephemeral = "shots-1", true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Cmd, "--no-outpost") {
		t.Fatalf("a throwaway lab with no outpost: the seed runs %v, want --no-outpost", s.Seed.Cmd)
	}
}

// Seeded platform history (#1790) is for a capture: an hour of the server's
// own figures lands only when a throwaway lab asks for it, so a learner's lab
// and a scale lab never carry fabricated platform health.
func TestPlanPlatformHistory(t *testing.T) {
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--platform-history") {
		t.Fatalf("a lab without the option: the seed runs %v, want no --platform-history", s.Seed.Cmd)
	}
	o := testOptions()
	o.PlatformHistory = true
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("a learner's lab with platform history: %v, want a refusal naming --ephemeral", err)
	}
	o.Project, o.Ephemeral = "shots-1", true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Cmd, "--platform-history") {
		t.Fatalf("a throwaway lab with platform history: the seed runs %v, want --platform-history", s.Seed.Cmd)
	}
	// A throwaway scale lab takes it too (#2932): the one world's captures.
	sc := scaleOptions()
	sc.PlatformHistory = true
	if s, err = Plan(sc); err != nil || !slices.Contains(s.Seed.Cmd, "--platform-history") {
		t.Fatalf("a throwaway scale lab with platform history: %v %v, want the seed to take it", err, s.Seed.Cmd)
	}
	sc.Ephemeral = false
	if _, err := Plan(sc); err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("a kept scale lab with platform history: %v, want a refusal naming --ephemeral", err)
	}
}

// The scale path's parity (#2932, ADR-2863): a scale lab takes what the dev
// fleet's lab does. With no outpost it runs none and its seed lays the plan
// down unwired; with --sso its seed configures single sign-on and Dex runs
// beside it; a walkthrough's cadence sets the report window; --scene seeds the
// scenario's scene.
func TestPlanScaleLabTakesTheDevLabsOptions(t *testing.T) {
	o := scaleOptions()
	o.NoOutpost, o.SiteOutposts, o.Pushers = true, nil, nil
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Outposts) != 0 || s.Outpost.Name != "" || !slices.Contains(s.Seed.Cmd, "--no-outpost") || !slices.Contains(s.Seed.Cmd, "--systems") {
		t.Fatalf("a scale lab with no outpost: outposts %d %q, seed %v", len(s.Outposts), s.Outpost.Name, s.Seed.Cmd)
	}
	o = scaleOptions()
	o.SSO = true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if s.IdP.Name == "" || !slices.Contains(s.Seed.Cmd, "--sso") {
		t.Fatalf("a scale lab with --sso: idp %q, seed %v", s.IdP.Name, s.Seed.Cmd)
	}
	o = scaleOptions()
	o.Cadence = CadenceWalkthrough
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.Seed.Cmd, " "); !strings.Contains(got, "--report-seconds 10") {
		t.Fatalf("a walkthrough scale lab's seed %q, want --report-seconds 10", got)
	}
	o = scaleOptions()
	o.Scene = "training"
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(s.Seed.Cmd, " "), "--scene training") {
		t.Fatalf("a scale lab with its scene: seed %v, want --scene", s.Seed.Cmd)
	}
	if s, err = Plan(scaleOptions()); err != nil || slices.Contains(s.Seed.Cmd, "--scene") {
		t.Fatalf("a bare scale lab's seed %v (%v), want no --scene", s.Seed.Cmd, err)
	}
}

// A throwaway lab's collection report window (#1646): a walkthrough has a
// minute of video, and the platform's own 60s window would land the first
// delivery and poll figures as the recording ends, so the walkthrough
// profile's seed sets collection.report_seconds to 10. A learner's lab keeps
// the platform's setting (an operator's change to it survives a restart), as
// does a throwaway lab with no outpost, which has no collection to report and
// whose pages hold still for the docs shots.
func TestPlanWalkthroughLabReportsEvery10s(t *testing.T) {
	flag := func(cmd []string, name string) string {
		i := slices.Index(cmd, name)
		if i < 0 || i+1 >= len(cmd) {
			return ""
		}
		return cmd[i+1]
	}
	s, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--report-seconds") {
		t.Fatalf("a learner's lab: the seed runs %v, want the platform's report window left as it is", s.Seed.Cmd)
	}
	o := testOptions()
	o.Project, o.Ephemeral = "demo-1", true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if got := flag(s.Seed.Cmd, "--report-seconds"); got != "10" {
		t.Fatalf("a throwaway lab: --report-seconds %q in %v, want 10", got, s.Seed.Cmd)
	}
	o.NoOutpost = true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--report-seconds") {
		t.Fatalf("a throwaway lab with no outpost: the seed runs %v, want the report window left as it is", s.Seed.Cmd)
	}
}

// A cadence profile (#1277) names how often the lab's outpost checks in and
// probes, so the lab footprint can measure a lab at the product's default
// cadence beside the lab's own. A lab given none keeps the cadence it has
// always run at, an unknown one is refused, and each profile lands on the
// outpost's command line as its heartbeat and probe interval.
func TestPlanCadenceProfiles(t *testing.T) {
	flag := func(cmd []string, name string) string {
		i := slices.Index(cmd, name)
		if i < 0 || i+1 >= len(cmd) {
			return ""
		}
		return cmd[i+1]
	}
	cases := []struct {
		cadence   string
		ephemeral bool
		heartbeat string
		probe     string
		worklist  string
		simPoll   string
		bracket   string
	}{
		{"", false, "2s", "10s", "5s", "2s", "10s"},
		{"", true, "2s", "2s", "2s", "2s", "1s"},
		{"lab", true, "2s", "10s", "5s", "2s", "10s"},
		{"walkthrough", false, "2s", "2s", "2s", "2s", "1s"},
		// The product's own: the outpost's and the simulator's defaults, so
		// the profile cannot drift from what a deployment runs.
		{"default", true, outpost.DefaultHeartbeat.String(), outpost.DefaultProbeEvery.String(), outpost.DefaultWorklistEvery.String(), simoutpost.DefaultPoll.String(), "1m"},
	}
	for _, c := range cases {
		o := testOptions()
		o.Cadence = c.cadence
		if c.ephemeral {
			o.Project, o.Ephemeral = "foot-1", true
		}
		s, err := Plan(o)
		if err != nil {
			t.Fatalf("cadence %q: %v", c.cadence, err)
		}
		if got := flag(s.Outpost.Cmd, "--heartbeat"); got != c.heartbeat {
			t.Errorf("cadence %q: --heartbeat %q in %v, want %s", c.cadence, got, s.Outpost.Cmd, c.heartbeat)
		}
		if got := flag(s.Outpost.Cmd, "--poll"); got != c.simPoll {
			t.Errorf("cadence %q: --poll %q in %v, want %s", c.cadence, got, s.Outpost.Cmd, c.simPoll)
		}
		if got := flag(s.Outpost.Cmd, "--worklist-every"); got != c.worklist {
			t.Errorf("cadence %q: --worklist-every %q in %v, want %s", c.cadence, got, s.Outpost.Cmd, c.worklist)
		}
		if got := flag(s.Outpost.Cmd, "--probe-every"); got != c.probe {
			t.Errorf("cadence %q: --probe-every %q in %v, want %q", c.cadence, got, s.Outpost.Cmd, c.probe)
		}
		// The server is told the bracket its closed loop takes and the
		// cadence its outpost runs at (#1647), so Platform health counts the
		// poll targets the outpost really ran.
		env := map[string]string{}
		for _, kv := range s.Server.Env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		if got := env["OMNIGLASS_CLOSED_LOOP_BRACKET"]; got != c.bracket {
			t.Errorf("cadence %q: closed-loop bracket %q, want %s", c.cadence, got, c.bracket)
		}
		if got := env["OMNIGLASS_CLOSED_LOOP_HEARTBEAT"]; got != c.heartbeat {
			t.Errorf("cadence %q: closed-loop heartbeat %q, want %s", c.cadence, got, c.heartbeat)
		}
		if got := env["OMNIGLASS_CLOSED_LOOP_PROBE_EVERY"]; got != c.probe {
			t.Errorf("cadence %q: closed-loop probe interval %q, want %q", c.cadence, got, c.probe)
		}
		if _, err := closedloop.ParseSettings(closedloop.RawSettings{Bracket: env["OMNIGLASS_CLOSED_LOOP_BRACKET"],
			Heartbeat: env["OMNIGLASS_CLOSED_LOOP_HEARTBEAT"], ProbeEvery: env["OMNIGLASS_CLOSED_LOOP_PROBE_EVERY"]}, outpost.DefaultHeartbeat); err != nil {
			t.Errorf("cadence %q: the server would refuse its closed-loop settings: %v", c.cadence, err)
		}
	}
	o := testOptions()
	o.Cadence = "fast"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "walkthrough") {
		t.Fatalf("an unknown cadence: %v, want a refusal listing the profiles", err)
	}
}

func scaleOptions() Options {
	o := testOptions()
	o.Project, o.Ephemeral, o.Scenario, o.Systems = "omniglass-scale", true, "corporate", 100
	o.Cadence = CadenceLab // as lab run gives a scale lab (runLabScenario)
	o.SiteOutposts = []SiteOutpost{
		{Name: "edge-hq", Token: "t-hq", TokenHash: "h-hq", Components: 230},
		{Name: "edge-regional-01", Token: "t-r1", TokenHash: "h-r1", Components: 68},
		{Name: "edge-branch-01", Token: "t-b1", TokenHash: "h-b1", Components: 24},
	}
	return o
}

// A scale lab runs one outpost container per site, in place of the dev outpost,
// each enrolled as its site's outpost with its own token, and each with the
// privilege the dev outpost has and nothing more.
func TestPlanScaleLabRunsOneOutpostPerSite(t *testing.T) {
	o := scaleOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if s.Outpost.Name != "" {
		t.Fatalf("a scale lab planned the dev outpost %s", s.Outpost.Name)
	}
	if len(s.Outposts) != len(o.SiteOutposts) {
		t.Fatalf("%d outpost containers for %d sites", len(s.Outposts), len(o.SiteOutposts))
	}
	containers := map[string]bool{}
	for i, n := range s.Outposts {
		site := o.SiteOutposts[i]
		if !slices.Contains(n.Env, "OMNIGLASS_OUTPOST_NAME="+site.Name) || !slices.Contains(n.Env, "OMNIGLASS_OUTPOST_TOKEN="+site.Token) {
			t.Errorf("outpost %s env %v does not enroll it as %s with its own token", n.Name, n.Env, site.Name)
		}
		if containers[n.Container] {
			t.Errorf("container %s planned twice", n.Container)
		}
		containers[n.Container] = true
		if n.Labels[LabelComposeService] != n.Name || n.Labels[LabelComposeHash] == "" {
			t.Errorf("outpost %s labels %v", n.Name, n.Labels)
		}
		if !slices.Equal(n.CapAdd, []string{"NET_ADMIN"}) || n.Publish != nil {
			t.Errorf("outpost %s caps %v publish %v", n.Name, n.CapAdd, n.Publish)
		}
	}
	var names []string
	for _, svc := range s.Services() {
		names = append(names, svc.Name)
	}
	want := []string{"db", "seed", "server", "edge-hq", "edge-regional-01", "edge-branch-01"}
	if !slices.Equal(names, want) {
		t.Fatalf("services %v, want %v", names, want)
	}
}

// The scale lab's seed resolves the scenario at the size and enrolls every
// site's outpost from the hashes it is handed, never the tokens.
func TestPlanScaleLabSeedEnrollsEverySiteOutpost(t *testing.T) {
	o := scaleOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(s.Seed.Cmd, " ")
	if cmd != "lab seed --scenario corporate --systems 100 --user dev --omnibot-replay corporate-outage" {
		t.Fatalf("seed command %q", cmd)
	}
	var hashes string
	for _, e := range s.Seed.Env {
		if v, ok := strings.CutPrefix(e, SiteOutpostTokenHashesEnv+"="); ok {
			hashes = v
		}
		for _, n := range o.SiteOutposts {
			if strings.Contains(e, n.Token) {
				t.Errorf("the seed's env %q carries %s's token", e, n.Name)
			}
		}
	}
	got, err := ParseSiteOutpostTokenHashes(hashes)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["edge-hq"] != "h-hq" || got["edge-branch-01"] != "h-b1" {
		t.Fatalf("token hashes %v", got)
	}
}

// A kept scale lab (#1633) tells its seed so, with a hidden --keep: the seed
// then keeps the fleet a database already holds and re-enrolls its outposts. A
// throwaway one's seed carries no --keep, so a database holding data stays
// refused.
func TestPlanScaleLabSeedCarriesKeepOnlyWhenKept(t *testing.T) {
	for _, tc := range []struct {
		ephemeral bool
		want      string
	}{
		{true, "lab seed --scenario corporate --systems 100 --user dev --omnibot-replay corporate-outage"},
		{false, "lab seed --scenario corporate --systems 100 --user dev --omnibot-replay corporate-outage --keep"},
	} {
		o := scaleOptions()
		o.Ephemeral = tc.ephemeral
		s, err := Plan(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(s.Seed.Cmd, " "); got != tc.want {
			t.Errorf("ephemeral %v: seed command %q, want %q", tc.ephemeral, got, tc.want)
		}
	}
}

// The stop line's restart hint (#1633) is the command that brings this lab
// back: a bare lab run for a learner's lab, and for a kept scale lab its own
// scenario, size and --keep (and its cadence, when not the lab's own), which
// a bare lab run would not bring back.
func TestRestartCommandNamesAKeptScaleLabsOwnFlags(t *testing.T) {
	if got := RestartCommand(testOptions()); got != "omniglass lab run --scenario empty" {
		t.Errorf("the empty install's lab: %q", got)
	}
	o := scaleOptions()
	o.Ephemeral, o.Systems, o.Cadence = false, 3000, CadenceLab
	if got := RestartCommand(o); got != "omniglass lab run --scenario corporate --systems 3000 --keep" {
		t.Errorf("a kept scale lab: %q", got)
	}
	o.Cadence = CadenceDefault
	if got := RestartCommand(o); got != "omniglass lab run --scenario corporate --systems 3000 --cadence default --keep" {
		t.Errorf("a kept scale lab at the default cadence: %q", got)
	}
	// A kept scale lab under a project of its own keeps its data there, so a
	// restart without that project would start an empty lab beside it.
	o.Cadence, o.Project = CadenceLab, "omniglass-scale-it-7"
	if got := RestartCommand(o); got != "omniglass lab run --scenario corporate --systems 3000 --project omniglass-scale-it-7 --keep" {
		t.Errorf("a kept scale lab under its own project: %q", got)
	}
	// A kept learner's lab with its scene (#2932) comes back with it.
	o.Project, o.Scene = ScaleProject, "training"
	if got := RestartCommand(o); got != "omniglass lab run --scenario corporate --systems 3000 --scene training --keep" {
		t.Errorf("a kept scale lab with its scene: %q", got)
	}
}

// The learner's lab (ADR-2863) is a scale lab in shape, kept in the learner's
// project, and comes back with a bare lab run: only what it changed of the
// default world is named.
func TestRestartCommandBringsTheLearnersLabBackBare(t *testing.T) {
	o := scaleOptions()
	o.Learner, o.Ephemeral, o.Project = true, false, DefaultProject
	o.Scenario, o.Systems, o.Scene = DefaultScenario, DefaultSystems, DefaultScene
	if got := RestartCommand(o); got != "omniglass lab run" {
		t.Errorf("the learner's lab: %q", got)
	}
	o.Project = "omniglass-lab-smoke-7"
	if got := RestartCommand(o); got != "omniglass lab run --project omniglass-lab-smoke-7" {
		t.Errorf("the learner's lab under its own project: %q", got)
	}
}

// The ready file names a scale lab's outposts (#2933): LAB_OUTPOST is the
// first site's, the headquarters', whose logs a recorder follows, and
// LAB_OUTPOSTS every one, which the recorders' guard watches.
func TestReadyVarsNameEverySiteOutpost(t *testing.T) {
	o := scaleOptions()
	o.Project = "ogwalk-1-ab"
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range ReadyVars(&Lab{Spec: s}, "ogp_x") {
		got[v[0]] = v[1]
	}
	if got["LAB_OUTPOST"] != s.Outposts[0].Container || !strings.HasPrefix(got["LAB_OUTPOST"], "ogwalk-1-ab-") {
		t.Errorf("LAB_OUTPOST = %q, want the first site's outpost %q", got["LAB_OUTPOST"], s.Outposts[0].Container)
	}
	if n := len(strings.Fields(got["LAB_OUTPOSTS"])); n != len(o.SiteOutposts) {
		t.Errorf("LAB_OUTPOSTS = %q, want all %d site outposts", got["LAB_OUTPOSTS"], len(o.SiteOutposts))
	}
}

// A scale lab's Postgres records commit timestamps, which `lab measure` reads
// the ingest lag from (a row's commit time less its probe time), and runs
// sized for the fleet it simulates (#1930): shared buffers from the host's
// memory, checkpoints spaced by time rather than forced by WAL volume, WAL
// compressed, and I/O timed so pg_stat_io says where a stall went. It never
// turns synchronous_commit off: the bus acks a batch once its commit returns.
// A dev lab's does none of it: it pays for nothing it does not read.
func TestPlanScaleLabSizesPostgres(t *testing.T) {
	o := scaleOptions()
	o.SharedBuffersMiB = 4096
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.DB.Cmd) == 0 || s.DB.Cmd[0] != "postgres" {
		t.Fatalf("a scale lab's database runs %q, want postgres with its settings", s.DB.Cmd)
	}
	got := map[string]string{}
	for i := 1; i < len(s.DB.Cmd); i += 2 {
		if s.DB.Cmd[i] != "-c" || i+1 >= len(s.DB.Cmd) {
			t.Fatalf("a scale lab's database runs %q, want postgres then -c name=value pairs", s.DB.Cmd)
		}
		name, value, _ := strings.Cut(s.DB.Cmd[i+1], "=")
		got[name] = value
	}
	for name, want := range map[string]string{
		"track_commit_timestamp": "on",
		"shared_buffers":         "4096MB",
		"max_wal_size":           "8GB",
		"checkpoint_timeout":     "15min",
		"wal_compression":        "lz4",
		"track_io_timing":        "on",
		"track_wal_io_timing":    "on",
	} {
		if got[name] != want {
			t.Errorf("a scale lab's database sets %s=%q, want %q (command %q)", name, got[name], want, s.DB.Cmd)
		}
	}
	if v, ok := got["synchronous_commit"]; ok {
		t.Errorf("a scale lab's database sets synchronous_commit=%s: the bus acks after commit and assumes it durable", v)
	}
	dev, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(dev.DB.Cmd) != 0 {
		t.Fatalf("a dev lab's database runs %q, want the image's own command", dev.DB.Cmd)
	}
}

// Shared buffers are at most a quarter of the Docker host's memory, never
// below Postgres's own 128 MB nor above 8 GB; a host not read (a plan
// rendered for the docs) gets 1 GB, which an 8 GB laptop carries.
func TestPostgresSharedBuffersIsAQuarterOfTheHostBounded(t *testing.T) {
	for _, tc := range []struct {
		mem  int64
		want int64
	}{
		{0, 1024},
		{256 << 20, 128},
		{2 << 30, 512},
		{8 << 30, 2048},
		{(8 << 30) + (3 << 20), 2048},
		{32 << 30, 8192},
		{128 << 30, 8192},
	} {
		if got := PostgresSharedBuffersMiB(tc.mem); got != tc.want {
			t.Errorf("a host of %d bytes: shared_buffers %d MiB, want %d", tc.mem, got, tc.want)
		}
	}
	o := scaleOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.DB.Cmd, " "); !strings.Contains(got, "shared_buffers=1024MB") {
		t.Fatalf("a scale lab planned for a host not read runs %q, want shared_buffers=1024MB", got)
	}
}

func TestPlanScaleLabNeedsASize(t *testing.T) {
	o := scaleOptions()
	o.Systems = 0
	if _, err := Plan(o); err == nil {
		t.Fatal("a scale lab with no size planned")
	}
	// A scale lab runs an outpost per site, or, with --no-outpost, none.
	o = scaleOptions()
	o.NoOutpost = true
	if _, err := Plan(o); err == nil {
		t.Fatal("a scale lab with no outpost and site outposts planned")
	}
	o = scaleOptions()
	o.SiteOutposts = nil
	if _, err := Plan(o); err == nil {
		t.Fatal("a scale lab with no site outposts and no --no-outpost planned")
	}
}

func TestParseSiteOutpostTokenHashesRefusesAMalformedPair(t *testing.T) {
	for _, s := range []string{"edge-hq", "=h", "edge-hq=", "a=b,c"} {
		if _, err := ParseSiteOutpostTokenHashes(s); err == nil {
			t.Errorf("%q parsed", s)
		}
	}
	if got, err := ParseSiteOutpostTokenHashes(""); err != nil || len(got) != 0 {
		t.Errorf("empty: %v %v", got, err)
	}
}

// The induced refusal is off by default and, set, rides to the scale seed
// (#1698): the seed is what attaches the device that answers the key no
// catalog holds. A dev lab has no plan for it to ride, so it is refused there.
func TestPlanScaleLabInducesAnUnregisteredKeyOnlyWhenAsked(t *testing.T) {
	s, err := Plan(scaleOptions())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--induce-unregistered") {
		t.Fatalf("the seed induces by default: %v", s.Seed.Cmd)
	}
	o := scaleOptions()
	o.InduceUnregistered = true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Cmd, "--induce-unregistered") {
		t.Fatalf("the seed command %v does not carry the knob", s.Seed.Cmd)
	}
	dev := testOptions()
	dev.InduceUnregistered = true
	if _, err := Plan(dev); err == nil || !strings.Contains(err.Error(), "--systems") {
		t.Fatalf("a dev lab with the knob: %v, want a refusal naming the scale lab", err)
	}
}

// The scale lab's health storyline (#2728) is made-up history for a capture,
// so the seed carries it only when asked, only for a throwaway lab, and only a
// scale lab has a scenario storyline to seed.
func TestPlanScaleLabSeedsHealthHistoryOnlyWhenAsked(t *testing.T) {
	s, err := Plan(scaleOptions())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Seed.Cmd, "--health-history") {
		t.Fatalf("the seed lands health history by default: %v", s.Seed.Cmd)
	}
	o := scaleOptions()
	o.HealthHistory = true
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Cmd, "--health-history") {
		t.Fatalf("the seed command %v does not carry the storyline", s.Seed.Cmd)
	}
	kept := scaleOptions()
	kept.HealthHistory, kept.Ephemeral = true, false
	if _, err := Plan(kept); err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("a kept scale lab with the storyline: %v, want a refusal naming --ephemeral", err)
	}
	dev := testOptions()
	dev.HealthHistory = true
	if _, err := Plan(dev); err == nil || !strings.Contains(err.Error(), "--systems") {
		t.Fatalf("a dev lab with the storyline: %v, want a refusal naming the scale lab", err)
	}
}

// Every service carries the fleet the lab seeded (#1719): the scenario, and
// for a scale lab its size, so a measurement of the running lab reads them
// from the lab itself and never from a flag that could disagree with it.
func TestPlanStampsTheFleetOnEveryService(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    Options
		want Fleet
	}{
		{"empty", testOptions(), Fleet{Scenario: "empty"}},
		{"scale", scaleOptions(), Fleet{Scenario: "corporate", Systems: 100}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Plan(tc.o)
			if err != nil {
				t.Fatal(err)
			}
			for _, svc := range s.Services() {
				got, err := FleetOf(svc.Labels)
				if err != nil {
					t.Fatalf("%s: %v", svc.Name, err)
				}
				if got != tc.want {
					t.Errorf("%s: fleet %+v, want %+v", svc.Name, got, tc.want)
				}
			}
		})
	}
}

// FleetOf reads the fleet back from a container's labels, and refuses a
// container a build before the labels started, or one whose size label is
// not a count, rather than guess.
func TestFleetOf(t *testing.T) {
	for _, tc := range []struct {
		name    string
		labels  map[string]string
		want    Fleet
		wantErr string
	}{
		{"scale", map[string]string{LabelLabScenario: "corporate", LabelLabSystems: "300"}, Fleet{Scenario: "corporate", Systems: 300}, ""},
		{"empty", map[string]string{LabelLabScenario: "empty"}, Fleet{Scenario: "empty"}, ""},
		{"unlabelled", map[string]string{LabelLab: "omniglass-scale"}, Fleet{},
			"name no scenario: it was brought up by a build before the fleet labels, so stop it and bring it up again with this build's `lab run`"},
		{"bad size", map[string]string{LabelLabScenario: "corporate", LabelLabSystems: "lots"}, Fleet{},
			`size label omniglass.lab.systems="lots" is not a count of systems`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FleetOf(tc.labels)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err %v, want it to say %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("FleetOf = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// #1892: every lab outpost runs inside the limits an edge box would give it: one
// CPU, so its automatic lane count is one figure on any host, and memory
// sized from the cost model for its site's components, with the Go runtime
// told where the wall is so it collects before the kernel kills. The
// database, the seed and the server run unbounded.
func TestPlanBoundsEveryOutpostAndOnlyTheOutposts(t *testing.T) {
	// Each site above the floor and none alike, so an outpost sized from the
	// wrong site, or from none, shows.
	sized := scaleOptions()
	for i := range sized.SiteOutposts {
		sized.SiteOutposts[i].Components = 600 + 400*i
	}
	for _, o := range []Options{testOptions(), scaleOptions(), sized} {
		s, err := Plan(o)
		if err != nil {
			t.Fatal(err)
		}
		components := map[string]int{OutpostName: 0}
		if o.Scale() {
			components = map[string]int{}
			for _, n := range o.SiteOutposts {
				components[n.Name] = n.Components
			}
		}
		outposts := 0
		for _, svc := range s.Services() {
			if svc.Name == "outpost" {
				svc.Name = OutpostName
			}
			c, isOutpost := components[svc.Name]
			if !isOutpost {
				if svc.CPUs != 0 || svc.MemoryBytes != 0 {
					t.Errorf("%s capped at %g CPUs and %d bytes, want no cap", svc.Name, svc.CPUs, svc.MemoryBytes)
				}
				continue
			}
			outposts++
			if svc.CPUs != OutpostCPULimit(c) || svc.MemoryBytes != OutpostMemoryLimit(c) {
				t.Errorf("outpost %s capped at %g CPUs and %d bytes, want %g and %d for %d components",
					svc.Name, svc.CPUs, svc.MemoryBytes, OutpostCPULimit(c), OutpostMemoryLimit(c), c)
			}
			if want := GoMemLimitEnv(svc.MemoryBytes); !slices.Contains(svc.Env, want) {
				t.Errorf("outpost %s env %v, want %s", svc.Name, svc.Env, want)
			}
		}
		if outposts != len(components) {
			t.Errorf("%d bounded outposts, want %d", outposts, len(components))
		}
	}
}

// An outpost's memory cap is twice the cost model's figure for its components,
// never under a floor that holds a small site's collector peaks.
func TestOutpostMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		components int
		wantMiB    int64
	}{
		{0, 512},     // the dev lab's outpost, sized by the floor
		{143, 512},   // a 3,000-system lab's branch: 2 x (36 + 128.7) = 329.4, under the floor
		{467, 913},   // a regional: 2 x (36 + 420.3) = 912.6, rounded up
		{1609, 2969}, // the hq: 2 x (36 + 1448.1) = 2968.2, rounded up
	} {
		if got := OutpostMemoryLimit(tc.components); got != tc.wantMiB<<20 {
			t.Errorf("OutpostMemoryLimit(%d) = %d MiB, want %d", tc.components, got>>20, tc.wantMiB)
		}
	}
}

// An outpost's CPU cap is sized from its site's load, the cost model's steady
// figure with half again for bursts, rounded up to a half CPU, never under the
// one-CPU edge box (#3130): the hq of a 3,000-system lab, 1,846 components,
// ran throttled and skipped a third of its due polls at a flat one.
func TestOutpostCPULimit(t *testing.T) {
	for _, tc := range []struct {
		components int
		want       float64
	}{
		{0, 1},     // the dev lab's outpost: the floor
		{143, 1},   // a branch: 1.5 x (0.01 + 0.143) = 0.23, under the floor
		{467, 1},   // a regional: 1.5 x 0.477 = 0.72, under the floor
		{600, 1},   // 1.5 x 0.61 = 0.915, still under
		{700, 1.5}, // 1.5 x 0.71 = 1.065, rounded up to a half
		{1846, 3},  // the hq: 1.5 x 1.856 = 2.78, rounded up to a half
	} {
		if got := OutpostCPULimit(tc.components); got != tc.want {
			t.Errorf("OutpostCPULimit(%d) = %g, want %g", tc.components, got, tc.want)
		}
	}
}

// The cap is never under the steady CPU the capacity check plans for the same
// outpost, so the preflight and the caps read one model: a site the check
// counts at N cores is never capped below N.
func TestOutpostCPULimitCoversTheCapacityEstimate(t *testing.T) {
	for _, n := range []int{0, 1, 50, 143, 467, 700, 1846, 5000} {
		steady := MeasuredCost.Outpost.plus(MeasuredCost.Component, n).CPU
		if got := OutpostCPULimit(n); got < steady {
			t.Errorf("OutpostCPULimit(%d) = %g, under the estimate's %g cores", n, got, steady)
		}
		if n > 0 && OutpostCPULimit(n) < OutpostCPULimit(n-1) {
			t.Errorf("OutpostCPULimit(%d) fell from %d components", n, n-1)
		}
	}
}

// The Go runtime's soft limit sits a tenth under the container's, so the
// collector tightens before the kernel's limit is reached.
func TestGoMemLimitEnv(t *testing.T) {
	if got := GoMemLimitEnv(512 << 20); got != "GOMEMLIMIT=460MiB" {
		t.Errorf("GoMemLimitEnv(512 MiB) = %q, want GOMEMLIMIT=460MiB", got)
	}
}

// A changed cap is a changed container: compose's config hash carries it, and
// a service with no cap hashes as it did before caps existed, so an uncapped
// server or database is not recreated by the change.
func TestConfigHashCarriesTheLimits(t *testing.T) {
	s := Service{Image: "omniglass", Cmd: []string{"outpost", "run"}}
	// The hash this service had before #1892.
	if got, want := configHash(s), "223f28fb9e41be1b699cb80a84f83db519a526d4e493ac1f2ddc4e7456c34042"; got != want {
		t.Errorf("uncapped config hash = %s, want %s as before caps", got, want)
	}
	seen := map[string]string{}
	for _, c := range []struct {
		name   string
		cpus   float64
		memory int64
	}{{"bare", 0, 0}, {"1 CPU, 512 MiB", 1, 512 << 20}, {"1 CPU, 1 GiB", 1, 1 << 30}, {"2 CPUs, 1 GiB", 2, 1 << 30}} {
		s.CPUs, s.MemoryBytes = c.cpus, c.memory
		h := configHash(s)
		if prev, dup := seen[h]; dup {
			t.Errorf("config hash for %s equals %s's", c.name, prev)
		}
		seen[h] = c.name
	}
}

// WithImage re-points the omniglass image's services (the seed, the server,
// the outpost and every site's outpost) and nothing else, leaving the receiver
// as it was.
func TestSpecWithImageRepointsOnlyTheOmniglassServices(t *testing.T) {
	o := testOptions()
	o.Systems, o.Scenario = 20, "corporate"
	o.SiteOutposts = []SiteOutpost{{Name: "edge-a", Token: "t", TokenHash: "h"}, {Name: "edge-b", Token: "t", TokenHash: "h"}}
	spec, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	got := spec.WithImage("sha256:pinned")
	if got.Seed.Image != "sha256:pinned" || got.Server.Image != "sha256:pinned" {
		t.Errorf("seed %q server %q, want the pinned image", got.Seed.Image, got.Server.Image)
	}
	if len(got.Outposts) != 2 {
		t.Fatalf("%d site outposts, want 2", len(got.Outposts))
	}
	for _, n := range got.Outposts {
		if n.Image != "sha256:pinned" {
			t.Errorf("site outpost %s runs %q, want the pinned image", n.Name, n.Image)
		}
	}
	if got.DB.Image != PostgresImage {
		t.Errorf("the database runs %q, want %q", got.DB.Image, PostgresImage)
	}
	if spec.Server.Image != o.Image || spec.Outposts[0].Image != o.Image {
		t.Errorf("the receiver changed: server %q outpost %q", spec.Server.Image, spec.Outposts[0].Image)
	}
}

// A lab given a model key (#2109) hands it to its server as an env-backed
// platform secret (#2223), with the assistant settings naming it: the seed
// seals nothing, and no other service sees the key. A setting the shell set
// itself wins over the alias's. A scale lab's omnibot is not its measurement,
// so it refuses one.
func TestPlanOmnibotKeyBecomesTheServersEnvSecret(t *testing.T) {
	o := testOptions()
	o.OmnibotKey = `ghp-"lab"-key`
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		OmnibotKeySecretEnv + `={"type":"api-key","fields":{"key":"ghp-\"lab\"-key"}}`,
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=openai",
		"OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET=" + OmnibotKeySecret,
	} {
		if !slices.Contains(s.Server.Env, want) {
			t.Fatalf("server env %v, want %s", s.Server.Env, want)
		}
	}
	for _, svc := range []Service{s.DB, s.Seed, s.Outpost} {
		for _, e := range svc.Env {
			if strings.Contains(e, "lab") && strings.Contains(e, "ghp-") {
				t.Fatalf("%s sees the model key: %s", svc.Name, e)
			}
		}
	}
	decl, err := secret.ParseEnv(s.Server.Env)
	if err != nil || len(decl) != 1 || decl[0].Name != OmnibotKeySecret || decl[0].Fields["key"] != `ghp-"lab"-key` {
		t.Fatalf("the server reads the alias as %+v, %v", decl, err)
	}

	o.ServerEnv = []string{"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=anthropic"}
	s, err = Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Server.Env, "OMNIGLASS_SETTING__ASSISTANT__PROVIDER=openai") {
		t.Fatalf("the alias overrode the shell's provider: %v", s.Server.Env)
	}

	s, err = Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.Server.Env {
		if strings.HasPrefix(e, secret.EnvPrefix) || strings.HasPrefix(e, "OMNIGLASS_SETTING__ASSISTANT__") {
			t.Fatalf("a lab with no key hands the server %s", e)
		}
	}
}

// A scale lab takes a live model's key the way a seeded lab does (#2298), so
// a demo or a capture shows omnibot against a corporate-size fleet; without
// one its server gets no key and no assistant settings.
func TestPlanScaleLabTakesOmnibotKey(t *testing.T) {
	sc := scaleOptions()
	sc.OmnibotKey = "ghp-lab-key"
	s, err := Plan(sc)
	if err != nil {
		t.Fatalf("a scale lab with a model key: %v", err)
	}
	for _, want := range []string{
		OmnibotKeySecretEnv + `={"type":"api-key","fields":{"key":"ghp-lab-key"}}`,
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=openai",
		"OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET=" + OmnibotKeySecret,
	} {
		if !slices.Contains(s.Server.Env, want) {
			t.Errorf("scale lab server env lacks %s: %v", want, s.Server.Env)
		}
	}

	s, err = Plan(scaleOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.Server.Env {
		if strings.HasPrefix(e, OmnibotKeySecretEnv) || strings.HasPrefix(e, "OMNIGLASS_SETTING__ASSISTANT__") {
			t.Fatalf("a scale lab with no key hands the server %s", e)
		}
	}
}

// Every OMNIGLASS_ variable a lab hands a service is one the binary may read:
// config.Get panics on an undeclared key, so a seed handed one it reads
// undeclared stops the lab before it is ready (#2109). A variable in a declared
// family (the settings layer's, #2223) is read through config.Environ, so its
// prefix declares it.
func TestPlanHandsOnlyDeclaredVariables(t *testing.T) {
	declared := map[string]bool{}
	for _, v := range config.Registry {
		declared[v.Key] = true
	}
	inFamily := func(key string) bool {
		for _, f := range config.Families {
			if strings.HasPrefix(key, f.Prefix) {
				return true
			}
		}
		return false
	}
	o := testOptions()
	o.OmnibotKey = "ghp-lab-key"
	o.ServerEnv = []string{"OMNIGLASS_SETTING__ASSISTANT__MODEL=openai.gpt-oss-20b-1:0"}
	for _, opts := range []Options{o, scaleOptions()} {
		s, err := Plan(opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, svc := range s.Services() {
			for _, e := range svc.Env {
				key, _, _ := strings.Cut(e, "=")
				if strings.HasPrefix(key, "OMNIGLASS_") && !declared[key] && !inFamily(key) {
					t.Errorf("%s is handed %s, which internal/config/registry.go does not declare", svc.Name, key)
				}
			}
		}
	}
}

// The host's settings variables (#2223) reach the lab's server alone, so its
// env settings layer resolves them; the seed, the database and the outpost
// never see them. An entry that is not a settings variable is refused.
func TestPlanSettingsEnvGoesToTheServerAlone(t *testing.T) {
	o := testOptions()
	model := "OMNIGLASS_SETTING__ASSISTANT__MODEL=openai.gpt-oss-20b-1:0"
	o.ServerEnv = []string{model}
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Server.Env, model) {
		t.Fatalf("server env %v, want %s", s.Server.Env, model)
	}
	sc := scaleOptions()
	sc.ServerEnv = []string{model}
	scale, err := Plan(sc)
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range []Spec{s, scale} {
		for _, svc := range plan.Services() {
			if svc.Name != plan.Server.Name && slices.Contains(svc.Env, model) {
				t.Fatalf("%s is handed the server's setting", svc.Name)
			}
		}
	}
	o.ServerEnv = []string{"OMNIGLASS_DSN=postgres://elsewhere"}
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "OMNIGLASS_DSN") {
		t.Fatalf("a non-settings entry: err = %v, want a refusal naming it", err)
	}
}

// The host's env secrets (#2223) reach the lab's server alone, as its
// settings variables do.
func TestPlanEnvSecretsGoToTheServerAlone(t *testing.T) {
	o := testOptions()
	key := `OMNIGLASS_SECRET__BEDROCK_KEY={"type":"api-key","fields":{"key":"sk-b"}}`
	o.ServerEnv = []string{key}
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Server.Env, key) {
		t.Fatalf("server env %v, want %s", s.Server.Env, key)
	}
	for _, svc := range s.Services() {
		if svc.Name != s.Server.Name && slices.Contains(svc.Env, key) {
			t.Fatalf("%s is handed the server's secret", svc.Name)
		}
	}
}

// A scale lab's outposts each load the world file its seed wrote for them
// (#2773), through a read-only mount of the data volume; the lab with no plan
// has no world, so its outpost is told of none and mounts nothing.
func TestPlanScaleLabGivesEachSiteOutpostItsWorldFile(t *testing.T) {
	s, err := Plan(scaleOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range s.Outposts {
		if want := simoutpost.WorldEnv + "=" + WorldFile(n.Name); !slices.Contains(n.Env, want) {
			t.Errorf("outpost %s env %v lacks %s", n.Name, n.Env, want)
		}
		if want := (Mount{Volume: "omniglass-scale_data", Target: dataDir, ReadOnly: true}); !slices.Equal(n.Mounts, []Mount{want}) {
			t.Errorf("outpost %s mounts %v, want only %v", n.Name, n.Mounts, want)
		}
	}
	dev, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range dev.Outpost.Env {
		if strings.HasPrefix(e, simoutpost.WorldEnv+"=") {
			t.Errorf("the lab with no plan names a world: %s", e)
		}
	}
	if len(dev.Outpost.Mounts) != 0 {
		t.Errorf("the lab with no plan mounts %v into its outpost", dev.Outpost.Mounts)
	}
}

// A lab told to offset the simulator's clock (#2800) hands each site outpost and
// the server, which starts meetings on that clock (#4301), the offset, and a lab not told hands it none, so the simulated world runs on
// real time as it did.
func TestPlanScaleLabGivesEachSiteOutpostTheClockOffset(t *testing.T) {
	o := scaleOptions()
	o.SimClockOffset = 36*time.Hour + 5*time.Minute
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	want := simoutpost.ClockOffsetEnv + "=36h5m0s"
	for _, n := range append(slices.Clone(s.Outposts), s.Server) {
		if !slices.Contains(n.Env, want) {
			t.Errorf("%s env %v lacks %s", n.Name, n.Env, want)
		}
	}
	plain, err := Plan(scaleOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range append(slices.Clone(plain.Outposts), plain.Server) {
		for _, e := range n.Env {
			if strings.HasPrefix(e, simoutpost.ClockOffsetEnv+"=") {
				t.Errorf("%s is told an offset it was not asked for: %s", n.Name, e)
			}
		}
	}
}

// The scenario names the hand-seeded dev fleet carried are gone, not aliased
// (#2935, ADR-2863): a name the lab does not know is refused naming the ones it
// does, and the four retired ones say they retired.
func TestCheckScenarioRefusesTheRetiredNamesNamingWhatExists(t *testing.T) {
	for _, ok := range []string{DefaultScenario, EmptyScenario} {
		if err := CheckScenario(ok); err != nil {
			t.Errorf("CheckScenario(%q) = %v, want it accepted", ok, err)
		}
	}
	for _, retired := range []string{"dev", "large", "degraded", "storm"} {
		err := CheckScenario(retired)
		if err == nil {
			t.Fatalf("CheckScenario(%q) accepted a retired scenario", retired)
		}
		for _, want := range []string{`unknown scenario "` + retired + `"`, "known: " + DefaultScenario, EmptyScenario, "retired"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("CheckScenario(%q) = %q, want it to contain %q", retired, err, want)
			}
		}
	}
	if err := CheckScenario("nope"); err == nil || strings.Contains(err.Error(), "retired") {
		t.Errorf("CheckScenario(nope) = %v, want an unknown-scenario error that does not claim a retirement", err)
	}
}

// A lab with a simulator per site gives each the address it answers the others
// on, its own name on the lab network, and one token they share (#3984). A lab
// with one simulator needs neither.
func TestPlanScaleLabLetsTheSiteSimulatorsAskEachOther(t *testing.T) {
	o := scaleOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Outposts) < 2 {
		t.Fatalf("the scale lab has %d outposts, the test needs two", len(s.Outposts))
	}
	token := simoutpost.PeerTokenEnv + "=" + peerToken(o.SiteOutposts)
	for _, n := range s.Outposts {
		if want := simoutpost.PeerAddrEnv + "=" + n.Name + ":9970"; !slices.Contains(n.Env, want) || !slices.Contains(n.Env, token) {
			t.Errorf("outpost %s env lacks %s or the shared token", n.Name, want)
		}
		if n.Publish != nil {
			t.Errorf("outpost %s publishes a port", n.Name)
		}
	}
	dev, err := Plan(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range dev.Outpost.Env {
		if strings.HasPrefix(e, "OMNIGLASS_SIM_PEER") {
			t.Errorf("the lab with one simulator names a peer setting: %s", strings.SplitN(e, "=", 2)[0])
		}
	}
}
