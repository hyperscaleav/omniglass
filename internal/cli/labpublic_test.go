package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// lab run --public (#3226) plans a public lab that starts over from the seed,
// and drops the assistant settings the shell holds, saying so, so omnibot
// plays its recording on it whatever .env.local carries. A model key named
// outright is refused rather than dropped.
func TestLabRunPublicPlansAFreshPublicLabOnTheRecording(t *testing.T) {
	t.Setenv("OMNIGLASS_SETTING__ASSISTANT__PROVIDER", "openai")
	t.Setenv("OMNIGLASS_SETTING__ASSISTANT__MODEL", "openai.gpt-oss-20b-1:0")
	var got lab.Config
	var out strings.Builder
	f := labFlags{scenario: "university", listen: lab.DefaultListen, project: lab.DefaultProject, public: true,
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}
	if err := runLab(context.Background(), &out, "test", f); err != nil {
		t.Fatal(err)
	}
	if !got.Public || !got.Fresh || !got.Learner || got.Scenario != "university" || got.Scene != "campus" {
		t.Fatalf("lab run --public plans public %v fresh %v learner %v %s/%s; want a fresh public learner's lab of the university with its campus scene",
			got.Public, got.Fresh, got.Learner, got.Scenario, got.Scene)
	}
	for _, e := range got.ServerEnv {
		if strings.HasPrefix(e, "OMNIGLASS_SETTING__ASSISTANT__") {
			t.Errorf("a public lab's server takes %s", e)
		}
	}
	if !strings.Contains(out.String(), "OMNIGLASS_SETTING__ASSISTANT__PROVIDER") || !strings.Contains(out.String(), "recording") {
		t.Errorf("lab run --public does not say it dropped the assistant settings:\n%s", out.String())
	}

	t.Setenv("OG_TEST_KEY", "sk-x")
	f.omnibotKeyEnv = "OG_TEST_KEY"
	if err := runLab(context.Background(), io.Discard, "test", f); err == nil || !strings.Contains(err.Error(), "recording") {
		t.Fatalf("lab run --public --omnibot-key-env: %v, want a refusal naming the recording", err)
	}
}

// signsIn reports whether a username and password sign in on the lab's
// database, and the roles the person holds when they do.
func signsIn(t *testing.T, gw *storage.PG, user, password string) (bool, []string) {
	t.Helper()
	u, err := gw.AuthenticatePassword(context.Background(), user, password)
	if errors.Is(err, storage.ErrBadCredentials) {
		return false, nil
	}
	if err != nil {
		t.Fatalf("sign in as %s: %v", user, err)
	}
	var roles []string
	for _, g := range u.Grants {
		roles = append(roles, g.Role)
	}
	return true, roles
}

// A public lab's seed (#3226) turns guest sign-in on and leaves it the only
// way in: the owner's well-known dev / dev does not sign in, nor does any
// person the scene seeds with the shared password, and the platform guest is
// there to sign in as, guest-only, with no password. Both seeds do it: a
// world's and the empty install's. A lab that is not public leaves guest
// sign-in off.
func TestAPublicLabsSeedLeavesTheGuestTheOnlyLogin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  func(ctx context.Context, out io.Writer) error
		scene []string
	}{
		{"the university with its campus scene", func(ctx context.Context, out io.Writer) error {
			return runLabScaleSeed(ctx, out, "university", lab.DefaultSystems, lab.LoginUser, lab.LoginPassword, "", nil,
				scaleSeedFlags{noOutpost: true, scene: "campus", public: true})
		}, []string{"operator", "tech-engineering"}},
		{"the empty install", func(ctx context.Context, out io.Writer) error {
			return runLabSeed(ctx, out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, true)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
			t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
			var out bytes.Buffer
			if err := tc.seed(ctx, &out); err != nil {
				t.Fatalf("a public seed: %v\n%s", err, out.String())
			}
			if strings.Contains(out.String(), lab.LoginPassword+"\n") {
				t.Errorf("the public seed's output names a password:\n%s", out.String())
			}
			gw, _, err := openLabDB(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer gw.Close()
			if ok, _ := signsIn(t, gw, lab.LoginUser, lab.LoginPassword); ok {
				t.Errorf("the owner's %s / %s signs in on a public lab", lab.LoginUser, lab.LoginPassword)
			}
			for _, person := range tc.scene {
				if ok, _ := signsIn(t, gw, person, "dev"); ok {
					t.Errorf("the scene's %s / dev signs in on a public lab", person)
				}
			}
			if on, err := gw.GuestEnabled(ctx); err != nil || !on {
				t.Fatalf("guest sign-in on a public lab: %v %v, want on", on, err)
			}
			g, err := gw.PlatformGuest(ctx)
			if err != nil {
				t.Fatalf("the platform guest on a public lab: %v", err)
			}
			var roles []string
			for _, gr := range g.Grants {
				roles = append(roles, gr.Role)
			}
			if g.Person.Username != lab.GuestUser || !rbac.GuestOnly(roles) {
				t.Fatalf("the platform guest is %s with roles %v, want %s, a guest and nothing more", g.Person.Username, roles, lab.GuestUser)
			}
			users, err := gw.ListUsers(ctx, scope.Set{All: true}, false)
			if err != nil {
				t.Fatal(err)
			}
			persons := 0
			for _, u := range users {
				if u.Person != nil {
					persons++
				}
			}
			if persons < 2+len(tc.scene) {
				t.Fatalf("the lab holds %d people, want the owner, the guest and the scene's", persons)
			}
		})
	}
}

// A public lab starts from an empty database, so no session or token a run
// before it handed out still works: its seed refuses a database that holds
// data.
func TestAPublicLabsSeedRefusesADatabaseThatHoldsData(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	if err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false); err != nil {
		t.Fatal(err)
	}
	if gw, _, err := openLabDB(ctx); err != nil {
		t.Fatal(err)
	} else {
		on, err := gw.GuestEnabled(ctx)
		gw.Close()
		if err != nil || on {
			t.Fatalf("guest sign-in on a lab that is not public: %v %v, want off", on, err)
		}
	}
	err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, true)
	if err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Fatalf("a public seed over a kept lab: %v, want a refusal naming --fresh", err)
	}
}

// A public lab renders as the showcase (#3226, #3225) unless the run names a
// presentation: lab run --public with no --presentation plans a showcase,
// which the lab hands its server, so /auth/status reports showcase; with
// --presentation lab it stays a lab.
func TestLabRunPublicImpliesTheShowcaseUnlessAPresentationIsNamed(t *testing.T) {
	plan := func(args ...string) lab.Config {
		t.Helper()
		cmd := newLabRunCmd("test", "")
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		presentation, _ := cmd.Flags().GetString("presentation")
		var got lab.Config
		f := labFlags{scenario: "university", listen: lab.DefaultListen, project: lab.DefaultProject, public: true,
			presentation: namedPresentation(cmd, presentation),
			start:        func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}
		if err := runLab(context.Background(), io.Discard, "test", f); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--public"}, lab.PresentationShowcase},
		{[]string{"--public", "--presentation", "lab"}, lab.PresentationLab},
		{[]string{"--public", "--presentation", "showcase"}, lab.PresentationShowcase},
	} {
		got := plan(tc.args...)
		if got.Presentation != tc.want {
			t.Errorf("lab run %v plans presentation %q, want %q", tc.args, got.Presentation, tc.want)
		}
		spec, err := lab.Plan(got.Options)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.Index(spec.Server.Cmd, "--presentation"); i < 0 || spec.Server.Cmd[i+1] != tc.want {
			t.Errorf("lab run %v runs its server as %v, want --presentation %s", tc.args, spec.Server.Cmd, tc.want)
		}
	}
	// A lab that is not public keeps the lab presentation it defaults to.
	cmd := newLabRunCmd("test", "")
	if err := cmd.ParseFlags(nil); err != nil {
		t.Fatal(err)
	}
	if got := namedPresentation(cmd, lab.PresentationLab); got != "" {
		t.Errorf("an unnamed presentation reads %q, want none named", got)
	}
}
