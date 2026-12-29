package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

const (
	testOwnerPassword = "quiet-harbor-lantern-42"
	testAddedPassword = "orange-boat-42x-walks"
)

// setOwnerPassword gives the seed the owner's password as lab run does: its
// hash, never the password.
func setOwnerPassword(t *testing.T, password string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(lab.OwnerPasswordHashEnv, hash)
}

// A kept lab whose owner has a password of their own (#4375) signs the owner
// in with it after the first start and after a restart, never with the
// well-known one, and nobody the scene seeds signs in with the shared one. A
// person someone added, and a scene person given a password of their own, keep
// theirs, with no failed sign-in counted against them. Both seeds do it.
func TestAKeptLabKeepsTheOwnersOwnPassword(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  func(ctx context.Context, out io.Writer) error
		scene []string
	}{
		{"the university with its campus scene", func(ctx context.Context, out io.Writer) error {
			return runLabScaleSeed(ctx, out, "university", lab.DefaultSystems, lab.LoginUser, lab.LoginPassword, "", nil,
				scaleSeedFlags{noOutpost: true, scene: "campus", keep: true})
		}, []string{"operator", "tech-engineering"}},
		{"the empty install", func(ctx context.Context, out io.Writer) error {
			return runLabSeed(ctx, out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
			t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
			setOwnerPassword(t, testOwnerPassword)
			var out bytes.Buffer
			if err := tc.seed(ctx, &out); err != nil {
				t.Fatalf("the first seed: %v\n%s", err, out.String())
			}
			gw, _, err := openLabDB(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer gw.Close()
			lockedDown := func(when string) {
				t.Helper()
				if ok, _ := signsIn(t, gw, lab.LoginUser, testOwnerPassword); !ok {
					t.Errorf("%s: the owner's own password does not sign in", when)
				}
				for _, person := range append([]string{lab.LoginUser}, tc.scene...) {
					if ok, _ := signsIn(t, gw, person, lab.LoginPassword); ok {
						t.Errorf("%s: %s signs in with the shared password", when, person)
					}
				}
			}
			lockedDown("after the first start")

			hashed := func() string {
				t.Helper()
				hash, err := auth.HashPassword(testAddedPassword)
				if err != nil {
					t.Fatal(err)
				}
				return hash
			}
			keeps := []string{"added-by-hand"}
			if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "added-by-hand", PasswordHash: hashed()}, scope.Set{All: true}); err != nil {
				t.Fatal(err)
			}
			if len(tc.scene) > 0 {
				if ok, err := gw.SetPassword(ctx, tc.scene[0], hashed()); err != nil || !ok {
					t.Fatalf("give %s a password: %v %v", tc.scene[0], ok, err)
				}
				keeps = append(keeps, tc.scene[0])
			}
			session := issueSession(t, gw, lab.LoginUser)

			// More restarts than wrong guesses lock an account.
			for range 6 {
				if err := tc.seed(ctx, &out); err != nil {
					t.Fatalf("a restart: %v\n%s", err, out.String())
				}
			}
			for _, person := range keeps {
				if ok, _ := signsIn(t, gw, person, testAddedPassword); !ok {
					t.Errorf("%s's own password does not sign in after the restarts", person)
				}
			}
			if _, err := gw.AuthenticateBearer(ctx, session); err != nil {
				t.Errorf("a restart with the same password ended the owner's session: %v", err)
			}
			lockedDown("after the restarts")
			if strings.Contains(out.String(), testOwnerPassword) || strings.Contains(out.String(), "argon2id") {
				t.Errorf("the seed's output carries the password or its hash:\n%s", out.String())
			}
		})
	}
}

func issueSession(t *testing.T, gw *storage.PG, user string) []byte {
	t.Helper()
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	if ok, err := gw.IssueBearerCredential(context.Background(), storage.BearerIssue{Username: user, SecretHash: hash, Prefix: prefix, Purpose: "session", ExpiresAt: &expires}); err != nil || !ok {
		t.Fatalf("issue a session to %s: %v %v", user, ok, err)
	}
	return hash
}

// A lab first run with the well-known login and later given a password (#4375)
// locks everyone from before out whole. Anyone could have been its owner, so a
// token still ends where the intruder changed the password to hide it, and
// where the account is locked; guest sign-in goes off. Started again with none
// set it is the well-known login again, and setting one locks it out again.
func TestSettingAnOwnerPasswordEndsEverythingFromBefore(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	seed := func() {
		t.Helper()
		if err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	gw, _, err := openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	hash, err := auth.HashPassword(lab.LoginPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "operator", PasswordHash: hash}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	for _, round := range []string{"the first time", "after a start without it"} {
		if ok, _ := signsIn(t, gw, lab.LoginUser, lab.LoginPassword); !ok {
			t.Fatalf("%s: with no password set the well-known login does not sign in", round)
		}
		token := issueSession(t, gw, lab.LoginUser)
		if hash, err = auth.HashPassword("an-intruders-own-pw-1"); err != nil {
			t.Fatal(err)
		}
		if ok, err := gw.SetPassword(ctx, lab.LoginUser, hash); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "auth", map[string]any{"guest_enabled": true}); err != nil {
			t.Fatal(err)
		}
		for range 10 {
			_, _ = gw.AuthenticatePassword(ctx, "operator", "a wrong guess")
		}

		setOwnerPassword(t, testOwnerPassword)
		seed()
		if _, err := gw.AuthenticateBearer(ctx, token); err == nil {
			t.Errorf("%s: a token from the shared login outlived the new password", round)
		}
		if on, err := gw.GuestEnabled(ctx); err != nil || on {
			t.Errorf("%s: guest sign-in is still on: %v %v", round, on, err)
		}
		if people, err := gw.PeopleWithPassword(ctx, lab.LoginPassword); err != nil || len(people) > 0 {
			t.Errorf("%s: %v still have the shared password (%v)", round, people, err)
		}

		t.Setenv(lab.OwnerPasswordHashEnv, "")
		seed()
	}
}

// lab run takes the owner's password from its environment (#4375): it plans
// the password and a hash of it, and refuses one the platform would refuse, an
// empty one (a blank line in a service file must not mean dev / dev) and one
// on a public lab, naming the variable and never the value. A sandbox is
// handed nothing of the shell's.
func TestLabRunTakesTheOwnersPassword(t *testing.T) {
	run := func(f labFlags) (lab.Config, error) {
		var got lab.Config
		f.scenario, f.listen, f.project = "university", lab.DefaultListen, lab.DefaultProject
		f.start = func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }
		err := runLab(context.Background(), io.Discard, "test", f)
		return got, err
	}
	got, err := run(labFlags{keep: true})
	if err != nil || got.OwnerPassword != "" || got.OwnerPasswordHash != "" {
		t.Fatalf("with nothing set: password %q hash %q, %v; want none", got.OwnerPassword, got.OwnerPasswordHash, err)
	}
	t.Setenv(lab.OwnerPasswordEnv, testOwnerPassword)
	if got, err = run(labFlags{keep: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := auth.VerifyPassword(testOwnerPassword, got.OwnerPasswordHash); err != nil || !ok || got.OwnerPassword != testOwnerPassword {
		t.Fatalf("lab run plans password %q, hash verifies %v %v", got.OwnerPassword, ok, err)
	}
	if got, err = run(labFlags{sandbox: true}); err != nil || got.OwnerPassword != "" {
		t.Errorf("a sandbox takes the shell's password: %q %v", got.OwnerPassword, err)
	}
	if _, err = run(labFlags{public: true}); err == nil || !strings.Contains(err.Error(), "--public") {
		t.Errorf("a public lab with an owner's password: %v, want a refusal", err)
	}
	for _, bad := range []string{"", "short-pw-9", "my-dev-password-77"} {
		t.Setenv(lab.OwnerPasswordEnv, bad)
		_, err := run(labFlags{keep: true})
		if err == nil || !strings.Contains(err.Error(), lab.OwnerPasswordEnv) {
			t.Errorf("password %q: %v, want a refusal naming the variable", bad, err)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal carries the password: %v", err)
		}
	}
}
