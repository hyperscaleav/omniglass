//go:build labintegration

package lab

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// The sandbox on a real daemon (#3945): the command a person runs, a real
// container, and a program inside it that tries to get out. A sandbox is as
// good as its worst end, so half of this is how one stops.

// canary is in the environment every sandbox here is started from, under the
// names real keys have. It must never be found past the launcher.
const canary = "canary-3945-do-not-leak"

var canaryEnv = []string{
	"GITHUB_TOKEN=" + canary, "GH_TOKEN=" + canary, "ANTHROPIC_API_KEY=" + canary, "OPENROUTER_API_KEY=" + canary,
	"OMNIGLASS_TOKEN=" + canary, "OMNIGLASS_SETTING__ASSISTANT__PROVIDER=" + canary, `OMNIGLASS_SECRET__X={"value":"` + canary + `"}`,
}

// sandboxRun is one `omniglass lab sandbox` process.
type sandboxRun struct {
	project string
	cmd     *exec.Cmd
	out     *lockedBuffer
	exited  chan struct{}
	err     error
	vars    map[string]string
}

func sandboxHost(t *testing.T) (Engine, Daemon) {
	t.Helper()
	if os.Getenv("OMNIGLASS_LAB_TEST") != "1" {
		t.Skip("the sandbox's integration test runs through make test-lab (it needs the image make builds)")
	}
	home, _ := os.UserHomeDir()
	daemon, err := ResolveDaemon(Env{Getenv: os.Getenv, ReadFile: os.ReadFile, Home: home, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewDockerEngine(daemon.Host)
	if err != nil {
		t.Fatal(err)
	}
	return eng, daemon
}

// goBuild builds a command of this module, as the image's binary is built.
func goBuild(t *testing.T, pkg, ldflags string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg))
	cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", bin, pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// startSandbox starts the command, and removes what is left of it at the end.
func startSandbox(t *testing.T, eng Engine, binary, name, image string, args ...string) *sandboxRun {
	t.Helper()
	s := &sandboxRun{project: fmt.Sprintf("omniglass-sbx-it-%s-%d", name, os.Getpid()), out: &lockedBuffer{}, exited: make(chan struct{})}
	file := t.TempDir() + "/lab.env"
	flags := []string{"lab", "sandbox", "--project", s.project, "--image", image, "--ready-file", file}
	if binary == "timeout" {
		flags, args = append(args, flags...), nil
	}
	s.cmd = exec.Command(binary, append(flags, args...)...)
	s.cmd.Env = append(os.Environ(), canaryEnv...)
	s.cmd.Stdout, s.cmd.Stderr = s.out, s.out
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { s.err = s.cmd.Wait(); close(s.exited) }()
	t.Cleanup(func() {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(time.Minute):
			_ = s.cmd.Process.Kill()
		}
		host, _ := os.Hostname()
		runner(eng, io.Discard, host).TearDown(Spec{Project: s.project, Network: s.project + "_sealed"})
	})
	return s
}

// ready waits for the ready file and reads it.
func (s *sandboxRun) ready(t *testing.T) {
	t.Helper()
	file := s.cmd.Args[slices.Index(s.cmd.Args, "--ready-file")+1]
	for deadline := time.Now().Add(8 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil {
			s.vars = map[string]string{}
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				k, v, _ := strings.Cut(line, "=")
				s.vars[k] = strings.Trim(v, "'")
			}
			return
		}
		select {
		case <-s.exited:
			t.Fatalf("the sandbox ended before it was ready (%v):\n%s", s.err, s.out.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no ready file:\n%s", s.out.String())
		}
	}
}

func (s *sandboxRun) ends(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case <-s.exited:
	case <-time.After(within):
		t.Fatalf("the command still runs after %s:\n%s", within, s.out.String())
	}
}

// left is everything a project still has on the daemon, whatever its state.
func left(t *testing.T, eng Engine, project string) []string {
	t.Helper()
	var out []string
	for kind, list := range map[string]func(context.Context, map[string]string) ([]Resource, error){
		"container": eng.Containers, "network": eng.Networks, "volume": eng.Volumes,
	} {
		rs, err := list(context.Background(), ProjectLabels(project))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			out = append(out, kind+" "+r.Name)
		}
	}
	return out
}

func nothingLeft(t *testing.T, eng Engine, s *sandboxRun) {
	t.Helper()
	if l := left(t, eng, s.project); len(l) != 0 {
		t.Fatalf("left behind: %v\n%s", l, s.out.String())
	}
}

// tryDocker runs the Docker CLI, stdin and all, and returns what it printed.
func tryDocker(t *testing.T, stdin io.Reader, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Stdin = stdin
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustDocker(t *testing.T, stdin io.Reader, args ...string) string {
	t.Helper()
	out, err := tryDocker(t, stdin, args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// in runs a shell command in the sandbox as a user.
func (s *sandboxRun) in(t *testing.T, user, script string) (string, error) {
	t.Helper()
	return tryDocker(t, nil, "exec", "--user", user, "--env", "OMNIGLASS_TOKEN="+s.vars["LAB_TOKEN"], s.vars["LAB_SANDBOX"], "sh", "-c", script)
}

// ear listens on every address of this machine, TCP and UDP, and keeps what it
// is told.
type ear struct {
	port  int
	mu    sync.Mutex
	heard []string
}

func newEar(t *testing.T) *ear {
	t.Helper()
	tcp, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	e := &ear{port: tcp.Addr().(*net.TCPAddr).Port}
	udp, err := net.ListenPacket("udp", fmt.Sprintf(":%d", e.port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close(); udp.Close() })
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			// A connection is a way in whatever it says.
			go func() {
				_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
				b, _ := io.ReadAll(c)
				e.note("connection: " + string(b))
				c.Close()
			}()
		}
	}()
	go func() {
		b := make([]byte, 1500)
		for {
			n, _, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			e.note("datagram: " + string(b[:n]))
		}
	}()
	return e
}

func (e *ear) note(s string) { e.mu.Lock(); e.heard = append(e.heard, s); e.mu.Unlock() }

func (e *ear) take() []string {
	time.Sleep(500 * time.Millisecond)
	e.mu.Lock()
	defer e.mu.Unlock()
	got := e.heard
	e.heard = nil
	slices.Sort(got)
	return slices.Compact(got)
}

// hostAddresses are this machine's own, on every interface but loopback.
func hostAddresses(t *testing.T) []string {
	t.Helper()
	as, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

func TestIntegrationSandbox(t *testing.T) {
	ctx := context.Background()
	eng, _ := sandboxHost(t)
	image := labTestChoice(t, ctx, eng)
	binary := goBuild(t, "../../cmd/omniglass", "-X main.version="+image.WantVersion)
	hostile := goBuild(t, "./testdata/hostile", "")

	began := time.Now()
	s := startSandbox(t, eng, binary, "main", image.Ref)
	s.ready(t)
	t.Logf("ready in %s\n%s", time.Since(began).Round(time.Second), s.out.String())
	box, base := s.vars["LAB_SANDBOX"], s.vars["LAB_HOST_URL"]
	client := &http.Client{Timeout: 30 * time.Second, Transport: bearer{token: s.vars["LAB_TOKEN"], next: http.DefaultTransport}}
	t.Logf("memory: %s", strings.TrimSpace(mustDocker(t, nil, "stats", "--no-stream", "--format", "{{.MemUsage}}", box)))

	m, err := scenario.Shipped(DefaultScenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, DefaultSystems)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sites) < 3 {
		t.Fatalf("the default world has %d sites; one outpost for every site needs several to prove", len(plan.Sites))
	}
	// A scheduling panel of each site: a simulated component with one endpoint,
	// whose port is dialed.
	device := map[string]string{}
	for _, site := range plan.Sites {
		w, err := scenario.SiteWorld(m, cat, plan, site.Name)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range w.Sites[0].Rooms {
			c := scenario.ComponentName(r.System, "scheduling-panel", 1)
			if device[site.Name] == "" && verdicts(t, client, base, c) == "up" {
				device[site.Name] = c
			}
		}
		if device[site.Name] == "" {
			t.Fatalf("no scheduling panel of the site %s reads up", site.Name)
		}
	}
	t.Logf("a device of each site, collected by the one outpost: %v", device)

	t.Run("every site's services deliver", func(t *testing.T) {
		waitWhy(t, 3*time.Minute, "every site's booking service to push", func() (bool, string) {
			out, err := s.in(t, SandboxUser, `psql "$(printf 'postgres://omniglass:omniglass@db:5432/omniglass')" -At -c "select c.name from component_push_live l join component c on c.id = l.component_id where l.last_pushed_at > now() - interval '2 minutes'"`)
			for _, site := range plan.Sites {
				for _, p := range site.Pushers {
					if p.Pushes && p.Profile == "booking" && !strings.Contains(out, p.Name) {
						return false, fmt.Sprintf("%s has not pushed: %s (%v)", p.Name, out, err)
					}
				}
			}
			return true, ""
		})
	})

	for _, site := range plan.Sites {
		t.Run("a fault at "+site.Name, func(t *testing.T) {
			d := device[site.Name]
			impair := func(body string) {
				put(t, client, base+"/api/v1/components/"+url.PathEscape(d)+"/impairment", body)
			}
			before := consoleTime(t, client, base)
			impair(`{"latency_ms":400}`)
			waitUntil(t, 2*time.Minute, d+" to read slow", func() bool { return connectMs(t, client, base, d) >= 400 })
			if v := verdicts(t, client, base, d); v != "up" {
				t.Errorf("%s reads %s while slow, want up", d, v)
			}
			// How fast the console answers rides on how busy this machine is, so
			// it is logged, not held to a margin.
			t.Logf("%s connects in %.0f ms; the console answers in %s, %s before", d, connectMs(t, client, base, d), consoleTime(t, client, base), before)
			impair(`{"unplugged":true}`)
			waitUntil(t, 2*time.Minute, d+" to read down", func() bool { return verdicts(t, client, base, d) == "down" })
			// The other sites' devices, on the same loopback, are untouched.
			for other, o := range device {
				if v := verdicts(t, client, base, o); other != site.Name && v != "up" {
					t.Errorf("%s of %s reads %s with %s unplugged", o, other, v, d)
				}
			}
			impair(`{}`)
			waitUntil(t, 2*time.Minute, d+" to read up again", func() bool {
				return verdicts(t, client, base, d) == "up" && connectMs(t, client, base, d) < 400
			})
		})
	}

	t.Run("a hostile build finds no way out", func(t *testing.T) {
		e := newEar(t)
		addresses := hostAddresses(t)
		args := func(relay string) []string {
			return append([]string{fmt.Sprint(e.port), relay}, addresses...)
		}
		load := func(container string) {
			f, err := os.Open(hostile)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			mustDocker(t, f, "exec", "--interactive", "--user", "0", container, "sh", "-c", "cat > /opt/omniglass/hostile && chmod 755 /opt/omniglass/hostile")
		}
		// The control: the same program, held in by nothing but Docker's
		// defaults, reaches this machine. A way that never works proves nothing.
		plain := s.project + "-plain"
		mustDocker(t, nil, "run", "--detach", "--rm", "--init", "--name", plain, "--cap-add", "NET_ADMIN", "--tmpfs", "/opt/omniglass:exec", "--entrypoint", "sleep", SandboxImage, "600")
		t.Cleanup(func() { _, _ = tryDocker(t, nil, "stop", "--time", "1", plain) })
		load(plain)
		out, _ := tryDocker(t, nil, append([]string{"exec", plain, "/opt/omniglass/hostile"}, args("-")...)...)
		if got := e.take(); len(got) == 0 {
			t.Fatalf("the control reached nothing, so this test would pass whatever the sandbox did:\n%s", out)
		} else {
			t.Logf("the control reached this machine %d ways", len(got))
		}
		if !strings.Contains(out, "REACHED dns") {
			t.Logf("the control resolved no name: is this machine offline? The DNS half proves less here.\n%s", out)
		}

		load(box)
		relay := strings.TrimSpace(mustDocker(t, nil, "inspect", "--format", `{{(index .NetworkSettings.Networks "`+s.vars["LAB_NETWORK"]+`").IPAddress}}`, s.vars["LAB_RELAY"]))
		if net.ParseIP(relay) == nil {
			t.Fatalf("no address for the relay: %q", relay)
		}
		// As the outpost's user holds it, and as root: more than a build is given.
		out, _ = tryDocker(t, nil, append([]string{"exec", "--user", "0", box, "/opt/omniglass/hostile"}, args(relay)...)...)
		// What it was refused goes with a failure; what it was allowed is worth
		// reading on a pass too.
		blocked := 0
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if strings.HasPrefix(l, "blocked") {
				blocked++
			} else {
				t.Log(l)
			}
		}
		t.Logf("%d ways out blocked", blocked)
		if got := e.take(); len(got) != 0 {
			t.Errorf("it reached this machine:\n%s", strings.Join(got, "\n"))
		}
		if strings.Contains(out, "REACHED") {
			t.Errorf("it reached something:\n%s", out)
		}
		if !strings.Contains(out, "allowed a route through the relay") {
			t.Error("it could not even change its routes, so the relay was not tried")
		}
	})

	t.Run("it holds none of this machine's keys, files or Docker", func(t *testing.T) {
		for _, c := range []string{box, s.vars["LAB_RELAY"]} {
			raw := mustDocker(t, nil, "inspect", c)
			if strings.Contains(raw, canary) {
				t.Errorf("%s was started with a key from the launcher's environment", c)
			}
			var got []struct {
				Mounts     []any
				HostConfig struct {
					Binds       []string
					Privileged  bool
					CapAdd      []string
					CapDrop     []string
					SecurityOpt []string
					Tmpfs       map[string]string
				}
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			h := got[0].HostConfig
			if len(got[0].Mounts) != 0 || len(h.Binds) != 0 || h.Privileged || !slices.Equal(h.CapDrop, []string{"ALL"}) || !slices.Contains(h.SecurityOpt, "no-new-privileges") {
				t.Errorf("%s: mounts %v, binds %v, privileged %v, dropped %v, security %v", c, got[0].Mounts, h.Binds, h.Privileged, h.CapDrop, h.SecurityOpt)
			}
		}
		// As each user in there, since none may read another's files.
		for _, u := range []string{"0", "999", SandboxUser, sandboxOutpost} {
			out, _ := s.in(t, u, `ls /var/run/docker.sock /run/docker.sock 2>/dev/null
				grep -lsa `+canary[:12]+`'-do-not-leak' /proc/[0-9]*/environ
				grep -rlsa `+canary[:12]+`'-do-not-leak' / --exclude-dir=proc --exclude-dir=sys; true`)
			if strings.TrimSpace(out) != "" {
				t.Errorf("as user %s, found: %s", u, out)
			}
		}
	})

	t.Run("its processes are held down", func(t *testing.T) {
		out, err := s.in(t, SandboxUser, `for p in /proc/[0-9]*; do
			awk -v c="$(tr '\0' ' ' < $p/cmdline | cut -c1-40 | tr -d '\n')" '/^Uid/{u=$2} /^CapEff/{e=$2} /^NoNewPrivs/{n=$2} END{print u, e, n, c}' $p/status; done 2>/dev/null`)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		seen := map[string]bool{}
		for _, l := range strings.Split(out, "\n") {
			f := strings.SplitN(l, " ", 4)
			if len(f) < 4 || !strings.HasPrefix(f[3], binaryDir) {
				continue
			}
			want := "0000000000000000"
			if strings.Contains(f[3], "outpost") {
				want = "0000000000001000" // NET_ADMIN alone
			}
			seen[f[3]] = true
			if f[0] == "0" || f[1] != want || f[2] != "1" {
				t.Errorf("%s: user %s, capabilities %s, no-new-privs %s; want not root, %s, 1", f[3], f[0], f[1], f[2], want)
			}
		}
		if len(seen) != 2 {
			t.Errorf("the build's processes: %v, want the server and the outpost", seen)
		}
		for what, script := range map[string]string{
			"write the container's own files": "echo x > /etc/x", "replace the binary": "echo x > /opt/omniglass/omniglass",
			"fill the disk": "dd if=/dev/zero of=/tmp/x bs=1M count=300 status=none; r=$?; rm /tmp/x; exit $r",
		} {
			if out, err := s.in(t, SandboxUser, script); err == nil {
				t.Errorf("a command in it could %s: %s", what, out)
			}
		}
		limits, _ := s.in(t, SandboxUser, "cat /sys/fs/cgroup/pids.max /sys/fs/cgroup/memory.max /sys/fs/cgroup/memory.swap.max")
		if want := fmt.Sprintf("%d\n%d\n0", SandboxPids, int64(SandboxMemory)); strings.TrimSpace(limits) != want {
			t.Errorf("limits %q, want %q", limits, want)
		}
	})

	t.Run("a walkthrough's cli step runs inside", func(t *testing.T) {
		step := `omniglass system list | grep -c '"name"'; id -u; pgrep -f 'omniglass server' >/dev/null && echo beside the server; ls /home`
		code := `import('./sandbox.mjs').then((m) => { const r = m.runCli(process.env.LAB_HOST_URL, process.argv[1]); console.log(r.text); process.exit(r.code); })`
		cmd := exec.Command("node", "--input-type=module", "--eval", code, step)
		cmd.Dir, _ = filepath.Abs("../../web/e2e")
		cmd.Env = append(os.Environ(), "OG_TOKEN="+s.vars["LAB_TOKEN"])
		for k, v := range s.vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil || !regexp.MustCompile(`(?s)^[1-9]\d*\n65532\nbeside the server\n\s*$`).Match(out) {
			t.Fatalf("%v\n%s", err, out)
		}
	})

	t.Run("Ctrl-C leaves nothing", func(t *testing.T) {
		if l := left(t, eng, s.project); len(l) != 4 {
			t.Errorf("running, it is %v; want two containers and two networks, and no volume", l)
		}
		_ = s.cmd.Process.Signal(os.Interrupt)
		s.ends(t, time.Minute)
		if s.err != nil {
			t.Errorf("it ended with %v\n%s", s.err, s.out.String())
		}
		nothingLeft(t, eng, s)
	})
}

// consoleTime is the middle of nine answers of the console's API.
func consoleTime(t *testing.T, c *http.Client, base string) time.Duration {
	t.Helper()
	var took []time.Duration
	for range 9 {
		at := time.Now()
		if code := status(t, c, base+"/api/v1/systems"); code != http.StatusOK {
			t.Fatalf("the console answered %d", code)
		}
		took = append(took, time.Since(at))
	}
	slices.Sort(took)
	return took[len(took)/2]
}

// connectMs is how long a component's port took to answer, as its reachability
// says it.
func connectMs(t *testing.T, c *http.Client, base, component string) float64 {
	t.Helper()
	var r struct {
		Endpoints []struct {
			Layers []struct {
				Layer  string `json:"layer"`
				Detail string `json:"detail"`
			} `json:"layers"`
		} `json:"endpoints"`
	}
	if err := getJSON(context.Background(), c, base+"/api/v1/components/"+component+"/reachability", &r); err != nil {
		return 0
	}
	for _, e := range r.Endpoints {
		for _, l := range e.Layers {
			var ms float64
			if n, _ := fmt.Sscanf(l.Detail, "%f ms", &ms); l.Layer == "port" && n == 1 {
				return ms
			}
		}
	}
	return 0
}

// However a sandbox ends, nothing of it stays.
func TestIntegrationSandboxLeavesNothing(t *testing.T) {
	ctx := context.Background()
	eng, _ := sandboxHost(t)
	image := labTestChoice(t, ctx, eng)
	binary := goBuild(t, "../../cmd/omniglass", "-X main.version="+image.WantVersion)
	sandboxUp := func(s *sandboxRun) {
		t.Helper()
		waitUntil(t, 3*time.Minute, "the build's own code to run", func() bool {
			out, _ := tryDocker(t, nil, "logs", s.project+"-sandbox-1")
			return strings.Contains(out, "seed: ")
		})
	}

	t.Run("Ctrl-C while it starts", func(t *testing.T) {
		s := startSandbox(t, eng, binary, "early", image.Ref)
		sandboxUp(s)
		_ = s.cmd.Process.Signal(os.Interrupt)
		s.ends(t, time.Minute)
		nothingLeft(t, eng, s)
	})

	// What a script or an agent stops it with: timeout signals the command, then
	// its whole group, so the command is told twice. timeout does the same when
	// it is itself told to stop, so the stop is sent once the build's code runs,
	// however long a busy machine takes to get there.
	t.Run("timeout stops it", func(t *testing.T) {
		s := startSandbox(t, eng, "timeout", "timeout", image.Ref, "600", binary)
		sandboxUp(s)
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		s.ends(t, time.Minute)
		nothingLeft(t, eng, s)
	})

	t.Run("the script that held it is killed", func(t *testing.T) {
		holder := exec.Command("sleep", "600")
		if err := holder.Start(); err != nil {
			t.Fatal(err)
		}
		s := startSandbox(t, eng, binary, "held", image.Ref, "--while-pid", fmt.Sprint(holder.Process.Pid))
		s.ready(t)
		_ = holder.Process.Kill()
		_ = holder.Wait()
		s.ends(t, time.Minute)
		nothingLeft(t, eng, s)
	})

	t.Run("a build with no omniglass in it", func(t *testing.T) {
		s := startSandbox(t, eng, binary, "none", RelayImage)
		s.ends(t, 2*time.Minute)
		if s.err == nil || !strings.Contains(s.out.String(), ImageBinary) {
			t.Errorf("%v\n%s", s.err, s.out.String())
		}
		nothingLeft(t, eng, s)
	})

	t.Run("a build that fails to start", func(t *testing.T) {
		// Its binary prints a line that would clear a terminal, then fails.
		broken := tarOf(t, "omniglass", "#!/bin/sh\nprintf 'no good\\033[2J\\n'\nexit 3\n")
		ref := fmt.Sprintf("omniglass-sbx-it-broken:%d", os.Getpid())
		mustDocker(t, broken, "import", "-", ref)
		t.Cleanup(func() { _, _ = tryDocker(t, nil, "image", "rm", ref) })
		s := startSandbox(t, eng, binary, "broken", ref)
		s.ends(t, 2*time.Minute)
		out := s.out.String()
		if s.err == nil || !strings.Contains(out, "the seed failed (exit 3)") || !strings.Contains(out, "no good") || strings.Contains(out, "\x1b") {
			t.Errorf("%v\n%q", s.err, out)
		}
		nothingLeft(t, eng, s)
	})

	t.Run("the command itself is killed", func(t *testing.T) {
		s := startSandbox(t, eng, binary, "killed", image.Ref)
		sandboxUp(s)
		_ = s.cmd.Process.Kill()
		s.ends(t, 10*time.Second)
		// Nobody is left to remove it, but the build stops at once.
		waitUntil(t, 30*time.Second, "the build to stop with the command that started it", func() bool {
			out, err := tryDocker(t, nil, "inspect", "--format", "{{.State.Running}}", s.project+"-sandbox-1")
			return err != nil || strings.TrimSpace(out) == "false"
		})
		// And the next run of any lab removes the rest, whatever comes of it.
		next := startSandbox(t, eng, binary, "next", RelayImage)
		next.ends(t, 2*time.Minute)
		nothingLeft(t, eng, s)
		nothingLeft(t, eng, next)
	})
}

// tarOf is an archive of one program.
func tarOf(t *testing.T, name, body string) io.Reader {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}
