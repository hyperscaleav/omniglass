//go:build labintegration

package lab

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A kept public lab (#3577) upgraded on a real daemon, as the demo machine
// upgrades it: seeded as a public lab on the previous release's image, stopped,
// then started with `--public --keep` on this build's image. The second start
// migrates the database the first left (more migrations applied, none lost),
// keeps what the first collected (its telemetry series and samples are all
// still there) without reseeding (the seed says it kept the install), and is
// still locked down: the guest session the first run handed out is refused,
// and a new guest sign-in works. OMNIGLASS_LAB_TEST_PREVIOUS_IMAGE names the
// previous release's image (ghcr.io/hyperscaleav/omniglass:v0.2.0, say); the
// test skips without it. OMNIGLASS_LAB_TEST_BINARY and OMNIGLASS_LAB_TEST_IMAGE
// run another build than make's, as the other lab tests do.
func TestIntegrationKeptPublicLabSurvivesAnUpgrade(t *testing.T) {
	if os.Getenv("OMNIGLASS_LAB_TEST") != "1" {
		t.Skip("the kept public lab runs through make test-lab (it needs the image make builds)")
	}
	previous := os.Getenv("OMNIGLASS_LAB_TEST_PREVIOUS_IMAGE")
	if previous == "" {
		t.Skip("set OMNIGLASS_LAB_TEST_PREVIOUS_IMAGE to the previous release's image to upgrade a kept public lab from it")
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
	binary := envOr("OMNIGLASS_LAB_TEST_BINARY", "../../bin/omniglass")
	image := os.Getenv("OMNIGLASS_LAB_TEST_IMAGE")
	project := fmt.Sprintf("omniglass-public-it-%d", os.Getpid())
	host, _ := os.Hostname()
	t.Cleanup(func() {
		r := runner(eng, &bytes.Buffer{}, host)
		r.TearDown(Spec{Project: project, Network: project + "_default"})
		vols, _ := eng.Volumes(context.Background(), ProjectLabels(project))
		for _, v := range vols {
			_ = eng.RemoveVolume(context.Background(), v.Name)
		}
	})

	// run starts the public lab on an image, waits for its ready file, and
	// returns its address, the guest session it signed in with, and how to
	// stop it (SIGTERM, then its output once it exits).
	run := func(name, image string, extra ...string) (base, session string, stop func() string) {
		t.Helper()
		file := t.TempDir() + "/lab.env"
		var out lockedBuffer
		args := append([]string{"lab", "run", "--scenario", EmptyScenario, "--public",
			"--project", project, "--port", "0", "--ready-file", file}, extra...)
		if image != "" {
			args = append(args, "--image", image)
		}
		cmd := exec.Command(binary, args...)
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+daemon.Host)
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		stop = func() string {
			t.Helper()
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case err := <-exited:
				if err != nil {
					t.Fatalf("%s: the stopped lab exited %v:\n%s", name, err, out.String())
				}
			case <-time.After(3 * time.Minute):
				_ = cmd.Process.Kill()
				t.Fatalf("%s: the lab did not stop on SIGTERM:\n%s", name, out.String())
			}
			return out.String()
		}
		deadline := time.Now().Add(6 * time.Minute)
		for {
			if _, err := os.Stat(file); err == nil {
				break
			}
			select {
			case err := <-exited:
				t.Fatalf("%s: the lab exited before it was ready (%v):\n%s", name, err, out.String())
			default:
			}
			if time.Now().After(deadline) {
				stop()
				t.Fatalf("%s: no ready file:\n%s", name, out.String())
			}
			time.Sleep(time.Second)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		vars := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			k, v, _ := strings.Cut(line, "=")
			vars[k] = strings.Trim(v, "'")
		}
		return vars["LAB_HOST_URL"], vars["LAB_TOKEN"], stop
	}
	// count reads one figure from the lab's database, through its own
	// Postgres container, which is up while the lab runs.
	count := func(query string) int {
		t.Helper()
		out, err := exec.Command("docker", "exec", project+"-db-1", "psql", "-U", "omniglass", "-d", "omniglass", "-tAc", query).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", query, err, out)
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("%s: %q", query, out)
		}
		return n
	}
	me := func(base, session string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+session)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	base, firstSession, stop := run("the previous release", previous)
	if code := me(base, firstSession); code != http.StatusOK {
		t.Fatalf("the previous release's guest session: %d, want it signed in", code)
	}
	// Let the server measure itself for a moment, so there is telemetry to keep.
	time.Sleep(20 * time.Second)
	shipped, err := filepath.Glob("../../db/migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	migrations := count("select count(*) from schema_migrations")
	if migrations >= len(shipped) {
		t.Fatalf("the previous release applied %d migrations and this build ships %d: %s is not an older release, so there is no upgrade to prove", migrations, len(shipped), previous)
	}
	series := count("select count(*) from metric_series")
	samples := count("select count(*) from metric")
	if series == 0 || samples == 0 {
		t.Fatalf("the previous release's lab collected %d series and %d samples, want some to keep", series, samples)
	}
	first := stop()
	// Run without --keep, the first lab still keeps its volumes, and its stop
	// line (printed after teardown, not the ready banner) names the restart
	// that brings it back kept: --public --keep.
	if !strings.Contains(first, "--public --keep` picks up where you left off") {
		t.Errorf("the previous release's stop line does not say how to keep it:\n%s", first)
	}

	base, session, stop := run("this build", image, "--keep")
	if code := me(base, firstSession); code != http.StatusUnauthorized {
		t.Errorf("the guest session the previous release handed out, after the upgrade: %d, want it refused", code)
	}
	if code := me(base, session); code != http.StatusOK {
		t.Errorf("a new guest sign-in after the upgrade: %d, want it signed in", code)
	}
	if got := count("select count(*) from schema_migrations"); got != len(shipped) {
		t.Errorf("after the upgrade %d migrations are applied, want every one of this build's %d (the previous release applied %d)", got, len(shipped), migrations)
	}
	if got := count("select count(*) from metric_series"); got < series {
		t.Errorf("after the upgrade %d metric series, want the previous release's %d kept", got, series)
	}
	if got := count("select count(*) from metric"); got < samples {
		t.Errorf("after the upgrade %d samples, want the previous release's %d kept", got, samples)
	}
	second := stop()
	if !strings.Contains(second, "kept this lab's install") {
		t.Errorf("the upgraded run's seed did not keep the install:\n%s", second)
	}
	if !strings.Contains(second, "guest sign-in") {
		t.Errorf("the upgraded run is not locked down to guest sign-in:\n%s", second)
	}
}
