package cli

import (
	"context"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// sandboxAndLab are the configs `lab sandbox` and a throwaway `lab run` make of
// one scenario.
func sandboxAndLab(t *testing.T, scenario string, systems int, scene string) (sandbox, run lab.Config, said string) {
	t.Helper()
	var out strings.Builder
	at := func(into *lab.Config, sealed bool) {
		f := labFlags{scenario: scenario, systems: systems, scene: scene, project: "p-1", listen: lab.DefaultListen, sandbox: sealed,
			start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { *into = cfg; return nil }}
		f.script.ephemeral = true
		if err := runLab(context.Background(), &out, "test", f); err != nil {
			t.Fatal(err)
		}
	}
	at(&run, false)
	out.Reset()
	at(&sandbox, true)
	return sandbox, run, out.String()
}

// The sandbox and lab run ask their seed for one fleet (#3945): the same world,
// size, scene, faults and components, on one outpost where the lab has one a
// site. That one seed lays down the same fleet either way is
// TestOneOutpostSeedsTheSameFleetAsAnOutpostPerSite.
func TestSandboxAsksForTheLabsFleet(t *testing.T) {
	for _, c := range []struct {
		scenario, scene string
		systems         int
	}{{"corporate", "", 0}, {"university", "", 0}, {"corporate", "", 40}} {
		sandbox, run, _ := sandboxAndLab(t, c.scenario, c.systems, c.scene)
		if !sandbox.Sandbox || !sandbox.OneOutpost || run.Sandbox || run.OneOutpost {
			t.Errorf("%s: sandbox %v on one outpost %v, lab run %v on %v", c.scenario, sandbox.Sandbox, sandbox.OneOutpost, run.Sandbox, run.OneOutpost)
		}
		if len(sandbox.SiteOutposts) != 1 || sandbox.SiteOutposts[0].Name != run.SiteOutposts[0].Name {
			t.Errorf("%s: outposts %v, want the lab's first alone", c.scenario, sandbox.SiteOutposts)
		}
		var components int
		for _, o := range run.SiteOutposts {
			components += o.Components
		}
		if sandbox.SiteOutposts[0].Components != components {
			t.Errorf("%s: it waits on %d components, the lab on %d", c.scenario, sandbox.SiteOutposts[0].Components, components)
		}
		names := func(ps []lab.Pusher) (out []string) {
			for _, p := range ps {
				out = append(out, p.Name)
			}
			return out
		}
		if !slices.Equal(names(sandbox.Pushers), names(run.Pushers)) || slices.ContainsFunc(sandbox.Pushers, func(p lab.Pusher) bool { return p.Outpost != sandbox.SiteOutposts[0].Name }) {
			t.Errorf("%s: pushers %+v, want the lab's, all on the one outpost", c.scenario, sandbox.Pushers)
		}
		// Everything else is the lab's.
		for _, o := range []*lab.Config{&sandbox, &run} {
			o.Sandbox, o.OneOutpost, o.SharedBuffersMiB, o.SiteOutposts, o.Pushers, o.ScaleRun = false, false, 0, nil, nil, nil
		}
		if !reflect.DeepEqual(sandbox, run) {
			t.Errorf("%s: the sandbox's config is not the lab's:\n%+v\n%+v", c.scenario, sandbox, run)
		}
	}
}

// Nothing of the shell's goes into a sandbox, where lab run forwards its
// settings and secrets to the server.
func TestSandboxTakesNothingFromTheShell(t *testing.T) {
	t.Setenv("OMNIGLASS_SETTING__ASSISTANT__MODEL", "from-the-shell")
	t.Setenv("OMNIGLASS_SECRET__KEY", `{"type":"api-key","fields":{"key":"from-the-shell"}}`)
	sandbox, run, said := sandboxAndLab(t, "corporate", 0, "")
	if len(run.ServerEnv) != 2 {
		t.Fatalf("lab run forwards %v; this test needs it to forward both", run.ServerEnv)
	}
	if len(sandbox.ServerEnv) != 0 || sandbox.OmnibotKey != "" || strings.Contains(said, "from-the-shell") {
		t.Errorf("the sandbox was handed %v", sandbox.ServerEnv)
	}
}

func TestSandboxCommand(t *testing.T) {
	cmd := newLabSandboxCmd("test", "")
	// What would keep data, open the console or hand it something is not there.
	for _, name := range []string{"keep", "listen", "public", "omnibot-key-env", "fresh", "sso", "no-outpost"} {
		if cmd.Flags().Lookup(name) != nil {
			t.Errorf("lab sandbox takes --%s", name)
		}
	}
	for _, name := range []string{"image", "scenario", "systems", "scene", "port", "ready-file", "while-pid", "ready-timeout"} {
		if f := cmd.Flags().Lookup(name); f == nil || f.Hidden {
			t.Errorf("lab sandbox does not show --%s", name)
		}
	}
	cmd.SetArgs([]string{"--scenario", "empty"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "simulated world") {
		t.Errorf("--scenario empty: %v", err)
	}
}

// A second signal right after the first is the same stop told twice (timeout
// does it), and must not cut the sandbox's removal short. Without the grace the
// second ends this test's own process.
func TestASandboxToldTwiceToStopStillCleansUp(t *testing.T) {
	ctx, stop := labSignals(context.Background(), 0, true)
	defer stop()
	for range 2 {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond)
	}
}

// The sandbox is for an image other than this binary's, so it does not warn of
// one.
func TestASandboxDoesNotWarnOfAnotherImage(t *testing.T) {
	var got lab.Config
	f := labFlags{scenario: "corporate", systems: 5, project: "p-1", listen: lab.DefaultListen, sandbox: true, image: "omniglass:pr-1",
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}
	f.script.ephemeral = true
	if err := runLab(context.Background(), io.Discard, "test", f); err != nil {
		t.Fatal(err)
	}
	if got.Image.Ref != "omniglass:pr-1" || got.Image.Warning != "" {
		t.Errorf("image %+v", got.Image)
	}
}
