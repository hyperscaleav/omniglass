package lab

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// Facts is what the lab guide renders (docs/src/generated/lab.json, via
// cmd/labgen on make gen): the topology the planner produces, with each
// container's privilege, and the guided walkthroughs a learner follows on the
// lab. Generated, never hand-written, so the guide cannot drift from what the
// lab runs; the drift test fails when it does.
type Facts struct {
	Published    string        `json:"published"`
	Containers   []FactService `json:"containers"`
	Volumes      []FactVolume  `json:"volumes"`
	Walkthroughs []Walkthrough `json:"walkthroughs"`
	Cadences     []FactCadence `json:"cadences"`
	// SmokeGap is why the smoke rung is the size it is (#2892).
	SmokeGap SmokeGap `json:"smoke_gap"`
}

// FactService is one row of the topology table.
type FactService struct {
	Name     string   `json:"name"`
	Image    string   `json:"image"`
	Command  string   `json:"command"`
	User     string   `json:"user"`
	Caps     []string `json:"caps"`
	Sysctls  []string `json:"sysctls"`
	Publish  string   `json:"publish"`
	RunsOnce bool     `json:"runs_once"`
	Role     string   `json:"role"`
	// Limits is the container's CPU and memory caps, empty when it has none.
	Limits string `json:"limits"`
}

// FactCadence is one cadence profile the lab's outpost runs at.
type FactCadence struct {
	Name          string `json:"name"`
	Heartbeat     string `json:"heartbeat"`
	ProbeEvery    string `json:"probe_every"`
	WorklistEvery string `json:"worklist_every"`
	// ReportEvery is the collection report window the profile's seed sets
	// (#1646), empty when it leaves the platform's own setting.
	ReportEvery string `json:"report_every"`
	// ClosedLoopBracket is how often the server brackets the outpost for
	// Platform health's closed loop.
	ClosedLoopBracket string `json:"closed_loop_bracket"`
	For               string `json:"for"`
}

// FactVolume is one named volume the lab keeps.
type FactVolume struct {
	Name  string `json:"name"`
	Holds string `json:"holds"`
}

// Walkthrough is a guided walkthrough's id, title and description, from its
// manifest (web/e2e/walkthroughs/<id>.yaml), and the CLI commands that stage
// its scene in a learner's lab (its setup, which the recorder makes off
// camera). Lab names what its lab runs beyond the dev fleet (#2362): sso is
// the identity provider, which only a script's lab runs (lab run --sso), so a
// learner's lab cannot follow that walkthrough. shaping is what the machine
// needs: a kernel that can drop and delay traffic (netem).
type Walkthrough struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Lab         []string `json:"lab"`
	Setup       []string `json:"setup"`
}

// SetupCommand is the CLI command that makes a walkthrough's setup item, a
// create through the API: POST /<resources> with body is
// `omniglass <resource> create --<field> <value>...`, fields in order. Only a
// top-level collection is a create the CLI spells this way.
func SetupCommand(apiPath string, body map[string]any) (string, error) {
	res, ok := strings.CutPrefix(apiPath, "/")
	parts := strings.Split(res, "/")
	refuse := fmt.Errorf("walkthrough setup: %q is not a collection the CLI creates in", apiPath)
	if !ok || res == "" || strings.ContainsAny(res, ":{}") {
		return "", refuse
	}
	var words []string
	switch {
	case len(parts) == 1 && collection(parts[0]):
		words = []string{"omniglass", strings.TrimSuffix(parts[0], "s"), "create"}
	case len(parts) == 3 && collection(parts[0]) && parts[1] != "" && collection(parts[2]):
		// A sub-collection of one named parent (a component's alarms):
		// `omniglass component alarm create <parent>`, as the CLI nests it.
		words = []string{"omniglass", strings.TrimSuffix(parts[0], "s"), strings.TrimSuffix(parts[2], "s"), "create", shellWord(parts[1])}
	default:
		return "", refuse
	}
	for _, k := range SortedKeys(body) {
		words = append(words, "--"+strings.ReplaceAll(k, "_", "-"), shellWord(setupValue(body[k])))
	}
	return strings.Join(words, " "), nil
}

// setupValue spells a body value as the flag takes it: an object or a list as
// the JSON the CLI parses, anything else as its plain text.
func setupValue(v any) string {
	switch v.(type) {
	case map[string]any, []any:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return fmt.Sprint(v)
}

// shellWord is v as one shell word that a copied command passes through
// as written: single-quoted when it holds anything a shell would split on
// or expand (a component address's $comp, a message's space), since double
// quotes still expand $.
func shellWord(v string) string {
	if !strings.ContainsAny(v, " \t\"'$`\\") {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// FormatLimits names a container's caps as the topology table shows them:
// "1 CPU, 512 MiB", either part left out when it has no cap.
func FormatLimits(cpus float64, memoryBytes int64) string {
	var parts []string
	if cpus != 0 {
		unit := "CPUs"
		if cpus == 1 {
			unit = "CPU"
		}
		parts = append(parts, fmt.Sprintf("%g %s", cpus, unit))
	}
	if memoryBytes != 0 {
		parts = append(parts, fmt.Sprintf("%d MiB", memoryBytes>>20))
	}
	return strings.Join(parts, ", ")
}

// collection reports whether a path segment names a collection: a plural word.
func collection(seg string) bool {
	return seg != "" && strings.HasSuffix(seg, "s") && !strings.ContainsAny(seg, "/:{}")
}

// learnerOptions is a bare lab run's plan options, the learner's lab: the
// default world resolved at its default size, one outpost per site, the
// site's pushers on it, and the default scene. A token is minted per run, so
// the table says so where one would be.
func learnerOptions() (Options, error) {
	const minted = "(minted per run)"
	o := Options{Image: "omniglass", Port: DefaultPort, Scenario: DefaultScenario, Systems: DefaultSystems,
		Scene: DefaultScene, Learner: true}
	m, err := scenario.Shipped(DefaultScenario)
	if err != nil {
		return Options{}, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return Options{}, err
	}
	p, err := scenario.Resolve(m, cat, DefaultSystems)
	if err != nil {
		return Options{}, err
	}
	o.Systems = p.Totals.Systems
	for _, site := range p.Sites {
		outpost := scenario.SiteOutpost(site.Name)
		o.SiteOutposts = append(o.SiteOutposts, SiteOutpost{Name: outpost, Token: minted, TokenHash: minted, Components: site.Simulated()})
		for _, ps := range site.Pushers {
			if !ps.Pushes {
				continue
			}
			o.Pushers = append(o.Pushers, Pusher{Name: ps.Name, Profile: ps.Profile, Outpost: outpost, Token: minted, TokenHash: minted, TokenPrefix: minted})
		}
	}
	return o, nil
}

// hostSized is how the topology table shows a setting the lab sizes to the
// host it runs on, which a generated page cannot know.
const hostSized = "(sized to this host)"

// hostSizedCommand is a container's command as the topology table shows it:
// Postgres's shared_buffers, which a run sizes to its host's memory (#1930),
// reads hostSized rather than the size for a host not read. Pure.
func hostSizedCommand(cmd []string) string {
	out := make([]string, len(cmd))
	for i, w := range cmd {
		if strings.HasPrefix(w, "shared_buffers=") {
			w = "shared_buffers=" + hostSized
		}
		out[i] = w
	}
	return strings.Join(out, " ")
}

// FactsJSON renders the facts for the default lab, reading the walkthrough
// manifests from walkthroughs (the web/e2e/walkthroughs directory).
func FactsJSON(walkthroughs fs.FS) ([]byte, error) {
	// The topology the lab guide renders is the learner's lab's (ADR-2863):
	// the default world at its default size with its scene, an outpost per
	// site and the site's pushers, each token minted per run.
	o, err := learnerOptions()
	if err != nil {
		return nil, err
	}
	spec, err := Plan(o)
	if err != nil {
		return nil, err
	}
	f := Facts{Published: fmt.Sprintf("%s:%d", DefaultListen, DefaultPort)}
	for _, s := range spec.Services() {
		row := FactService{Name: s.Name, Image: s.Image, Command: hostSizedCommand(s.Cmd),
			User: s.User, Caps: append([]string{}, s.CapAdd...), RunsOnce: s.OneOff, Role: s.Role,
			Limits: FormatLimits(s.CPUs, s.MemoryBytes)}
		if row.User == "" {
			row.User = "the image's (nonroot)"
			if s.Name == "db" {
				row.User = "the image's (postgres)"
			}
		}
		for _, k := range SortedKeys(s.Sysctls) {
			row.Sysctls = append(row.Sysctls, k+"="+s.Sysctls[k])
		}
		if s.Publish != nil {
			row.Publish = fmt.Sprintf("%s:%d -> %d", s.Publish.HostIP, s.Publish.HostPort, s.Publish.ContainerPort)
		}
		if row.Caps == nil {
			row.Caps = []string{}
		}
		if row.Sysctls == nil {
			row.Sysctls = []string{}
		}
		f.Containers = append(f.Containers, row)
	}
	for _, v := range spec.Volumes {
		f.Volumes = append(f.Volumes, FactVolume{Name: v.Name, Holds: v.Holds})
	}
	for _, c := range CadenceProfiles() {
		report := ""
		if c.ReportSeconds > 0 {
			report = (time.Duration(c.ReportSeconds) * time.Second).String()
		}
		f.Cadences = append(f.Cadences, FactCadence{Name: c.Name, Heartbeat: c.Heartbeat, ProbeEvery: c.ProbeEvery, WorklistEvery: c.WorklistEvery, ReportEvery: report, ClosedLoopBracket: c.ClosedLoopBracket, For: c.For})
	}
	if f.SmokeGap, err = SmokeGapFacts(); err != nil {
		return nil, err
	}
	names, err := fs.Glob(walkthroughs, "*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	for _, n := range names {
		b, err := fs.ReadFile(walkthroughs, n)
		if err != nil {
			return nil, err
		}
		var m struct {
			Title       string   `yaml:"title"`
			Description string   `yaml:"description"`
			Lab         []string `yaml:"lab"`
			Setup       []struct {
				Post string         `yaml:"post"`
				Body map[string]any `yaml:"body"`
			} `yaml:"setup"`
		}
		if err := yaml.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("walkthrough %s: %w", n, err)
		}
		w := Walkthrough{ID: strings.TrimSuffix(path.Base(n), ".yaml"), Title: m.Title, Description: m.Description, Lab: append([]string{}, m.Lab...), Setup: []string{}}
		for _, it := range m.Setup {
			// A fault, a custom verb (a command issued) and the waits between
			// them (put, a :verb post, until, pause, #2425) stage a moment the
			// recorder needs, not a thing a create makes: only the creates are
			// listed.
			if it.Post == "" || strings.Contains(path.Base(it.Post), ":") {
				continue
			}
			c, err := SetupCommand(it.Post, it.Body)
			if err != nil {
				return nil, fmt.Errorf("walkthrough %s: %w", n, err)
			}
			w.Setup = append(w.Setup, c)
		}
		f.Walkthroughs = append(f.Walkthroughs, w)
	}
	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
