package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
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
			return runLabSeed(ctx, out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, true, false)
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

// A public lab starts from an empty database unless it is kept, so no
// session or token a run before it handed out still works: without keep its
// seed refuses a database that holds data, naming the flag that keeps it
// (#3577) and the one that starts over.
func TestAPublicLabsSeedRefusesADatabaseThatHoldsData(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	if err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false); err != nil {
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
	err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, true, false)
	if err == nil || !strings.Contains(err.Error(), "--fresh") || !strings.Contains(err.Error(), "--keep") {
		t.Fatalf("a public seed over a kept lab: %v, want a refusal naming --keep and --fresh", err)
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

// A kept public lab (#3577) keeps its data across a restart and still starts
// locked down: its rows and its telemetry are there after the second start, a
// session and a token issued before it no longer authenticate, the owner's
// dev / dev and the scene's logins still do not sign in, and the guest, a
// guest and nothing more, is still the only way in. Without keep the same
// restart is refused, naming --keep. Both seeds do it: a world's and the
// empty install's.
func TestAKeptPublicLabKeepsItsDataAndRevokesEarlierSessions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  func(ctx context.Context, out io.Writer, first, keep bool) error
		scene []string
	}{
		{"the university with its campus scene", func(ctx context.Context, out io.Writer, first, keep bool) error {
			return runLabScaleSeed(ctx, out, "university", lab.DefaultSystems, lab.LoginUser, lab.LoginPassword, "", nil,
				scaleSeedFlags{noOutpost: true, scene: "campus", public: true, keep: keep, platformHistory: first})
		}, []string{"operator", "tech-engineering"}},
		{"the empty install", func(ctx context.Context, out io.Writer, first, keep bool) error {
			return runLabSeed(ctx, out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, first, false, true, keep)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			dsn := storagetest.NewDSN(t)
			t.Setenv("OMNIGLASS_DSN", dsn)
			t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
			var out bytes.Buffer
			if err := tc.seed(ctx, &out, true, false); err != nil {
				t.Fatalf("the first public seed: %v\n%s", err, out.String())
			}
			gw, _, err := openLabDB(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer gw.Close()
			all := scope.Set{All: true}
			product := "generic-device"
			if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "kept-public-added", ProductName: &product}, all, all, all, all, all); err != nil {
				t.Fatalf("add a component before the restart: %v", err)
			}
			samples := func() int {
				t.Helper()
				component, err := gw.EnsureServerComponent(ctx, lab.ServerName)
				if err != nil {
					t.Fatal(err)
				}
				s, err := gw.ListMetricSeries(ctx, "component", component, writerclass.DBPoolMax, 0, 100000)
				if err != nil {
					t.Fatal(err)
				}
				return len(s)
			}
			before := samples()
			if before == 0 {
				t.Fatal("the first seed wrote no platform history to keep")
			}
			// A visitor's session and a token, as a run before this one
			// handed them out.
			issue := func(user, purpose string) []byte {
				t.Helper()
				_, hash, prefix, err := auth.NewBearerToken()
				if err != nil {
					t.Fatal(err)
				}
				expires := time.Now().Add(time.Hour)
				if ok, err := gw.IssueBearerCredential(ctx, storage.BearerIssue{Username: user, SecretHash: hash, Prefix: prefix, Purpose: purpose, ExpiresAt: &expires}); err != nil || !ok {
					t.Fatalf("issue a %s to %s: %v %v", purpose, user, ok, err)
				}
				if _, err := gw.AuthenticateBearer(ctx, hash); err != nil {
					t.Fatalf("the %s issued to %s does not authenticate before the restart: %v", purpose, user, err)
				}
				return hash
			}
			earlier := map[string][]byte{
				"the guest's session": issue(lab.GuestUser, "session"),
				"the owner's token":   issue(lab.LoginUser, "token"),
			}

			// A model the lab's owner configured while it was theirs.
			if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "assistant", map[string]any{"provider": "openai"}); err != nil {
				t.Fatal(err)
			}

			err = tc.seed(ctx, io.Discard, false, false)
			if err == nil || !strings.Contains(err.Error(), "--keep") {
				t.Fatalf("a public restart on a kept database without keep: %v, want a refusal naming --keep", err)
			}
			out.Reset()
			if err := tc.seed(ctx, &out, false, true); err != nil {
				t.Fatalf("a kept public restart: %v\n%s", err, out.String())
			}

			if _, err := gw.GetComponent(ctx, "kept-public-added", all); err != nil {
				t.Errorf("the component added before the restart: %v, want it kept", err)
			}
			if after := samples(); after < before {
				t.Errorf("platform history after the restart: %d samples, want the %d from before kept", after, before)
			}
			for what, hash := range earlier {
				if _, err := gw.AuthenticateBearer(ctx, hash); err == nil {
					t.Errorf("%s, issued before the restart, still authenticates after it", what)
				}
			}
			if ok, _ := signsIn(t, gw, lab.LoginUser, lab.LoginPassword); ok {
				t.Errorf("the owner's %s / %s signs in on a kept public lab", lab.LoginUser, lab.LoginPassword)
			}
			for _, person := range tc.scene {
				if ok, _ := signsIn(t, gw, person, "dev"); ok {
					t.Errorf("the scene's %s / dev signs in on a kept public lab", person)
				}
			}
			if on, err := gw.GuestEnabled(ctx); err != nil || !on {
				t.Fatalf("guest sign-in on a kept public lab: %v %v, want on", on, err)
			}
			g, err := gw.PlatformGuest(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var roles []string
			for _, gr := range g.Grants {
				roles = append(roles, gr.Role)
			}
			if !rbac.GuestOnly(roles) {
				t.Fatalf("the platform guest holds %v after the restart, want a guest and nothing more", roles)
			}
			bindings, err := gw.GetSettingBindings(ctx, "platform")
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bindings {
				if b.Namespace == "assistant" && b.Doc["provider"] != nil {
					t.Errorf("a kept public lab's assistant settings name provider %v, want omnibot back on its recording", b.Doc["provider"])
				}
			}
			if !strings.Contains(out.String(), "public") {
				t.Errorf("the kept public seed does not say it is public:\n%s", out.String())
			}
		})
	}
}

// lab run --public --keep (#3577) plans a kept public lab: it does not start
// over, the seed is told to keep, and the stop line brings it back public and
// kept. Without --public the empty install still refuses --keep, since its
// lab keeps its data already.
func TestLabRunPublicKeepPlansAKeptPublicLab(t *testing.T) {
	var got lab.Config
	f := labFlags{scenario: "university", listen: lab.DefaultListen, project: lab.DefaultProject, public: true, keep: true,
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}
	if err := runLab(context.Background(), io.Discard, "test", f); err != nil {
		t.Fatal(err)
	}
	if !got.Public || !got.PublicKeep || got.Fresh {
		t.Fatalf("lab run --public --keep plans public %v kept %v fresh %v; want a kept public lab that does not start over", got.Public, got.PublicKeep, got.Fresh)
	}
	spec, err := lab.Plan(got.Options)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(spec.Seed.Cmd, "--public") || !slices.Contains(spec.Seed.Cmd, "--keep") {
		t.Errorf("a kept public lab runs its seed as %v, want --public --keep", spec.Seed.Cmd)
	}
	if cmd := lab.RestartCommand(got.Options); cmd != "omniglass lab run --scenario university --public --keep" {
		t.Errorf("a kept public lab's restart reads %q", cmd)
	}
	err = runLab(context.Background(), io.Discard, "test", labFlags{scenario: lab.EmptyScenario, keep: true})
	if err == nil || !strings.Contains(err.Error(), "--keep") {
		t.Fatalf("lab run --scenario empty --keep: %v, want the refusal it always gave", err)
	}
}
