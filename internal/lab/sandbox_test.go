package lab

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sandboxConfig is a sandbox's config as the command makes one: the learner's
// lab, thrown away, on one outpost.
func sandboxConfig() Config {
	cfg := testConfig()
	cfg.Options.Project, cfg.Options.Ephemeral, cfg.Options.OneOutpost = "sbx-1", true, true
	cfg.Options.Scenario, cfg.Options.Systems, cfg.Options.Scene, cfg.Options.Learner = "corporate", 20, "training", true
	cfg.Options.OutpostToken, cfg.Options.OutpostTokenHash = "", ""
	cfg.Options.SiteOutposts = []SiteOutpost{{Name: "edge-hq", Token: "tok'en", TokenHash: "aa", Components: 1}}
	cfg.Options.Port = 0
	cfg.Sandbox, cfg.ScaleRun = true, &ScaleRun{Timeout: 2 * time.Second}
	return cfg
}

func sandboxSpec(t *testing.T) (plan, sealed Spec) {
	t.Helper()
	plan, err := Plan(sandboxConfig().Options)
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err = plan.Sandboxed(); err != nil {
		t.Fatal(err)
	}
	return plan, sealed
}

// The sandbox starts what lab run starts: every command and setting of the
// plan's own containers, word for word, and no others of theirs. The shell
// reads the script here, so its quoting is proven with it.
func TestSandboxRunsTheLabsOwnCommands(t *testing.T) {
	plan, sealed := sandboxSpec(t)
	script := sealed.Sandbox.Box.Entrypoint[2]
	lines, ok := strings.CutPrefix(script, sandboxSupervisor)
	if !ok {
		t.Fatal("the script does not start with the supervisor")
	}
	// Each verb as a program that prints its words, one to a line.
	echo := `start() { echo "== $1"; shift; printf '%s\n' "$@"; }; once() { start "$@"; }; await() { :; }; keep() { :; }` + "\n"
	out, err := exec.Command("bash", "-c", echo+lines).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := map[string][]string{}
	var name string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if n, is := strings.CutPrefix(l, "== "); is {
			name = n
			continue
		}
		got[name] = append(got[name], l)
	}
	for _, svc := range []Service{plan.DB, plan.Seed, plan.Server, plan.Outposts[0]} {
		words := got[svc.Name]
		for _, e := range svc.Env {
			if !slices.Contains(words, e) {
				t.Errorf("%s lacks the setting %s", svc.Name, e)
			}
		}
		if i := strings.Index("\n"+strings.Join(words, "\n")+"\n", "\n"+strings.Join(svc.Cmd, "\n")+"\n"); i < 0 {
			t.Errorf("%s runs %v, lab run %v", svc.Name, words, svc.Cmd)
		}
	}
	if len(got) != 4 {
		t.Errorf("it starts %v, want the plan's four", SortedKeys(got))
	}
	if !slices.Contains(plan.Seed.Cmd, "--one-outpost") {
		t.Errorf("the seed %v is not told of the one outpost", plan.Seed.Cmd)
	}
}

func TestSandboxedConfines(t *testing.T) {
	plan, s := sandboxSpec(t)
	box, relay := s.Sandbox.Box, s.Sandbox.Relay
	if plan.Sandbox != nil || len(plan.Volumes) != 2 {
		t.Error("the plan it was made from changed")
	}
	if len(s.Volumes) != 0 || len(box.Mounts)+len(relay.Mounts) != 0 {
		t.Error("a sandbox has a volume")
	}
	if box.Publish != nil || relay.Publish == nil || relay.Publish.HostIP != "127.0.0.1" {
		t.Errorf("published: the box %v, the relay %v; want the relay's console port alone, on loopback", box.Publish, relay.Publish)
	}
	if !s.Sandbox.Sealed.Internal || s.Sandbox.Sealed.Options["com.docker.network.bridge.inhibit_ipv4"] != "true" ||
		s.Sandbox.Sealed.Options["com.docker.network.bridge.gateway_mode_ipv6"] != "isolated" || !s.Sandbox.Sealed.IPv6 {
		t.Errorf("the network is not sealed: %+v", s.Sandbox.Sealed)
	}
	if box.Image != SandboxImage || strings.Contains(strings.Join(box.Entrypoint, " "), plan.Server.Image) {
		t.Error("the sandbox's container is not the pinned Postgres image")
	}
	for _, svc := range []Service{box, relay} {
		opts, err := createOptions(svc, "net")
		if err != nil {
			t.Fatal(err)
		}
		h := opts.HostConfig
		if !slices.Equal(h.CapDrop, []string{"ALL"}) || !slices.Equal(h.SecurityOpt, []string{"no-new-privileges"}) || !h.ReadonlyRootfs || h.Privileged {
			t.Errorf("%s: capabilities dropped %v, security %v, read-only %v", svc.Name, h.CapDrop, h.SecurityOpt, h.ReadonlyRootfs)
		}
		if h.Memory == 0 || h.MemorySwap != h.Memory || h.NanoCPUs == 0 || h.PidsLimit == nil || *h.PidsLimit == 0 || h.LogConfig.Config["max-size"] == "" {
			t.Errorf("%s has no limit on something: %+v", svc.Name, h.Resources)
		}
		for k, v := range noWayOut() {
			if h.Sysctls[k] != v {
				t.Errorf("%s: %s=%q, want %s", svc.Name, k, h.Sysctls[k], v)
			}
		}
	}
	if len(relay.CapAdd) != 0 || !slices.Equal(box.CapAdd, []string{"SETUID", "SETGID", "NET_ADMIN"}) {
		t.Errorf("added: the relay %v, the box %v", relay.CapAdd, box.CapAdd)
	}
}

func TestSandboxedRefusesWhatItCannotSeal(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"a lab that keeps its data": func(o *Options) { o.Ephemeral, o.OneOutpost = false, false },
		"an outpost per site": func(o *Options) {
			o.OneOutpost = false
			o.SiteOutposts = append(o.SiteOutposts, SiteOutpost{Name: "edge-b", Components: 1})
		},
		"an identity provider":          func(o *Options) { o.SSO = true },
		"a console beyond this machine": func(o *Options) { o.Listen = "0.0.0.0" },
	} {
		o := sandboxConfig().Options
		change(&o)
		plan, err := Plan(o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := plan.Sandboxed(); err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
}

func sandboxRunner(eng Engine, out io.Writer) *Runner {
	r := testRunner(eng, out)
	r.DropsUnroutable = func(string) (bool, error) { return true, nil }
	return r
}

func TestRunSandbox(t *testing.T) {
	srv := fakeServerWithTokens(t, new(atomic.Int32))
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	var out bytes.Buffer
	r := sandboxRunner(eng, &out)
	cfg := sandboxConfig()
	cfg.PlantedFaults = []string{"Panel SNMP"}
	lab, err := r.Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"network sbx-1_sealed", "network sbx-1_front", "container sandbox", "container relay"}; !slices.Equal(eng.created, want) {
		t.Errorf("created %v, want %v", eng.created, want)
	}
	// Only the binary comes out of the image being tried, and the stream it went
	// in by stays open: closing it is what ends the sandbox.
	if eng.took != "sha256:"+cfg.Image.Ref+" "+ImageBinary || eng.stdin.String() != fakeBinary || eng.stdin.closed {
		t.Errorf("took %q, handed over %q, closed %v", eng.took, eng.stdin.String(), eng.stdin.closed)
	}
	if !slices.Equal(eng.cmds["sandbox"], []string{"22"}) {
		t.Errorf("told the size %v, want 22", eng.cmds["sandbox"])
	}
	vars := map[string]string{}
	for _, v := range ReadyVars(lab, "t") {
		vars[v[0]] = v[1]
	}
	for k, want := range map[string]string{
		"LAB_SANDBOX": "sbx-1-sandbox-1", "LAB_SERVER": "sbx-1-sandbox-1", "LAB_DB": "sbx-1-sandbox-1", "LAB_OUTPOSTS": "sbx-1-sandbox-1",
		"LAB_SANDBOX_USER": "65532:65532", "LAB_RELAY": "sbx-1-relay-1", "LAB_NETWORK": "sbx-1_sealed", "LAB_HOST_URL": srv.URL,
	} {
		if vars[k] != want {
			t.Errorf("%s=%q, want %q", k, vars[k], want)
		}
	}
	// The command it prints carries the sandbox's own token: one that named the
	// variable alone would hand the build whatever this shell holds.
	r.sandboxBanner(lab)
	if want := "-e OMNIGLASS_TOKEN=" + lab.token + " sbx-1-sandbox-1 omniglass"; lab.token == "" || !strings.Contains(out.String(), want) {
		t.Errorf("the banner has no %q:\n%s", want, out.String())
	}
	if strings.Contains(out.String(), "could not be checked") {
		t.Errorf("warned of a check that was made:\n%s", out.String())
	}
	r.TearDown(lab.Spec)
	if len(eng.containers)+len(eng.networks)+len(eng.volumes) != 0 {
		t.Errorf("left: %v %v %v", eng.containers, eng.networks, eng.volumes)
	}
}

func TestRunSandboxRefusesAMachineItCannotSealOn(t *testing.T) {
	var refused *PreflightError
	eng := newFakeEngine("")
	eng.host.MemBytes = 2 << 30
	if _, err := sandboxRunner(eng, io.Discard).Run(context.Background(), sandboxConfig()); !errors.As(err, &refused) || len(eng.created) != 0 {
		t.Errorf("too little memory: %v, created %v", err, eng.created)
	}
	// Found once the network is there, and nothing of it stays.
	eng = newFakeEngine("")
	r := sandboxRunner(eng, io.Discard)
	r.DropsUnroutable = func(string) (bool, error) { return true, &PreflightError{Cause: "no"} }
	if _, err := r.Run(context.Background(), sandboxConfig()); !errors.As(err, &refused) || len(eng.networks)+len(eng.containers) != 0 || eng.took != "" {
		t.Errorf("a machine that takes any packet: %v, networks %v", err, eng.networks)
	}
}

// Docker in a VM or on another machine: the sandbox starts, and says what it
// could not check.
func TestRunSandboxWarnsOfWhatItCannotCheck(t *testing.T) {
	srv := fakeServerWithTokens(t, new(atomic.Int32))
	var out bytes.Buffer
	r := sandboxRunner(newFakeEngine(strings.TrimPrefix(srv.URL, "http://")), &out)
	r.DropsUnroutable = func(string) (bool, error) { return false, nil }
	if _, err := r.Run(context.Background(), sandboxConfig()); err != nil || !strings.Contains(out.String(), "could not be checked") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

// The page's facts are the code's: its limits, and the ready file's names a
// script copies from it.
func TestTheSandboxPageStatesTheCodesFacts(t *testing.T) {
	b, err := os.ReadFile("../../docs/src/content/docs/developer/contributing/lab/sandbox.mdx")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Plan(sandboxConfig().Options)
	if err != nil {
		t.Fatal(err)
	}
	if plan, err = plan.Sandboxed(); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, v := range ReadyVars(&Lab{Spec: plan}, "t") {
		names[v[0]] = true
	}
	for _, n := range regexp.MustCompile(`LAB_[A-Z_]+`).FindAllString(string(b), -1) {
		if !names[n] {
			t.Errorf("the page names %s, which the ready file does not hold", n)
		}
	}
	for _, want := range []string{
		fmt.Sprintf("%d GiB of memory, %d CPUs and %d,%03d processes", SandboxMemory>>30, SandboxCPUs, SandboxPids/1000, SandboxPids%1000),
		"Docker 28", "LAB_SANDBOX_USER",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the page does not say %q", want)
		}
	}
}

func TestAPIAtLeast(t *testing.T) {
	for have, want := range map[string]bool{"1.48": true, "1.57": true, "2.0": true, "1.47": false, "1.9": false, "": false, "x.y": false} {
		if got := apiAtLeast(have, SandboxMinAPI); got != want {
			t.Errorf("API %q: %v, want %v", have, got, want)
		}
	}
}

func TestReadUnroutable(t *testing.T) {
	write := func(dir, name, v string) {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "rp_filter"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		bridge, all string
		refused     bool
	}{{"0", "0", true}, {"2", "0", false}, {"0", "1", false}, {"1", "2", false}} {
		dir := t.TempDir()
		write(dir, "br-1", c.bridge)
		write(dir, "all", c.all)
		if known, err := readUnroutable(dir, "br-1"); !known || (err != nil) != c.refused {
			t.Errorf("bridge %s, all %s: %v, want refused %v", c.bridge, c.all, err, c.refused)
		}
	}
	if known, err := readUnroutable(t.TempDir(), "br-1"); known || err != nil {
		t.Errorf("settings that are not here to read: known %v, %v", known, err)
	}
}

// A server in the sandbox cannot have the command that started it fetch what
// it cannot reach itself.
func TestWaryClientFollowsNoRedirect(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.URL.Path == "/go" {
			http.Redirect(w, r, "/only-this-machine", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	c := waryClient(&http.Client{Timeout: time.Second})
	if _, err := c.Get(srv.URL + "/go"); err == nil || !slices.Equal(asked, []string{"/go"}) {
		t.Errorf("err %v, asked for %v", err, asked)
	}
	if resp, err := c.Get(srv.URL + "/ok"); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("a plain answer: %v", err)
	}
}

// What the server being tried says reaches the terminal only as text: an escape
// in an answer's reason or a component's name could rewrite what was printed.
func TestTheServersWordsCannotDriveTheTerminal(t *testing.T) {
	c := waryClient(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Status: "401 \x1b[2Jfine", Body: http.NoBody}, nil
	})})
	resp, err := c.Get("http://127.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "401 [2Jfine" {
		t.Errorf("status %q", resp.Status)
	}
	notUp := &SitesNotUpError{Sandbox: true, States: []SiteState{{Outpost: "hq", Connected: true, Want: 1, Listed: 1, NotUp: []string{"dsp\x1b[2J at x"}}}}
	if got := notUp.Error(); strings.Contains(got, "\x1b") || !strings.Contains(got, "\n  hq: ") {
		t.Errorf("error %q", got)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSandboxSaid(t *testing.T) {
	logs := "sandbox: sealed: no route out, no IPv6, no names\nseed: one\ndb: noise\nseed: two\x1b[2J\r\ndb: noise\nsandbox: the seed failed (exit 3)\ndb: noise\n"
	if got, want := sandboxSaid(logs), "seed: one\nseed: two[2J\nsandbox: the seed failed (exit 3)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := sandboxSaid("a: 1\nb: 2\n"); got != "a: 1\nb: 2" {
		t.Errorf("with none stopped: %q", got)
	}
}

func TestRegularFileRefusesWhatIsNotOne(t *testing.T) {
	archive := func(h tar.Header, body string) io.Reader {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		h.Size = int64(len(body))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, body)
		_ = w.Close()
		return &b
	}
	for name, a := range map[string]io.Reader{
		"a link":        archive(tar.Header{Name: "omniglass", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, ""),
		"a folder":      archive(tar.Header{Name: "omniglass/", Typeflag: tar.TypeDir}, ""),
		"an empty file": archive(tar.Header{Name: "omniglass", Typeflag: tar.TypeReg}, ""),
		"nothing":       strings.NewReader(""),
	} {
		if _, _, err := regularFile(a); err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
	n, r, err := regularFile(archive(tar.Header{Name: "omniglass", Typeflag: tar.TypeReg}, "body"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(r); n != 4 || string(b) != "body" {
		t.Errorf("read %d %q", n, b)
	}
}
