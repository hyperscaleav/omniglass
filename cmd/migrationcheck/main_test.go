package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// git runs a git command in dir for a fixture repository.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("-- migrate:up\n\n-- migrate:down\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureRepo is a repository whose main holds two migrations, checked out on
// a branch that adds nothing yet: the shape a PR's checkout has against its
// base. Each case adds its migration to the working tree, as `make migration`
// would, without committing it.
func fixtureRepo(t *testing.T) (root, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	root = t.TempDir()
	dir = filepath.Join(root, "db", "migrations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q", "-b", "main")
	touch(t, dir, "20260101090000_init.sql")
	touch(t, dir, "20260102090000_widget.sql")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "base")
	git(t, root, "checkout", "-q", "-b", "feature")
	return root, dir
}

// clock is a day after every fixture stamp.
var clock = time.Date(2026, 1, 4, 9, 0, 0, 0, time.UTC)

func TestRun(t *testing.T) {
	for _, tc := range []struct {
		what   string
		add    string
		base   string
		code   int
		stderr []string
	}{
		{"a valid tree passes", "20260103090000_gadget.sql", "main", 0, nil},
		{"nothing added passes", "", "main", 0, nil},
		{
			"a migration older than the base's newest fails",
			"20260101120000_gadget.sql", "main", 1,
			[]string{"20260101120000_gadget.sql", "20260102090000_widget.sql", "make migration NAME="},
		},
		{
			"a migration taking a version the base holds fails twice: a duplicate, and not newer",
			"20260102090000_gadget.sql", "main", 1,
			[]string{"is taken by both", "not newer than"},
		},
		{"an unknown base is a usage error, not a pass", "20260103090000_gadget.sql", "no-such-ref", 2, []string{"no-such-ref"}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			root, dir := fixtureRepo(t)
			if tc.add != "" {
				touch(t, dir, tc.add)
			}
			var stdout, stderr bytes.Buffer
			code := run(options{Repo: root, Base: tc.base, Dir: "db/migrations", Now: clock}, &stdout, &stderr)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, tc.code, &stdout, &stderr)
			}
			for _, want := range tc.stderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr does not name %q:\n%s", want, &stderr)
				}
			}
			if tc.code == 0 && !strings.Contains(stdout.String(), "20260102090000") {
				t.Errorf("a pass does not name the base's newest version:\n%s", &stdout)
			}
		})
	}
}

// TestRunMergedNeverAdvisesARename is the push-to-main backstop: two PRs both
// went green and the older stamp merged second. Its remedy must not be a
// rename, since the migration may already be applied somewhere.
func TestRunMergedNeverAdvisesARename(t *testing.T) {
	root, dir := fixtureRepo(t)
	touch(t, dir, "20260101120000_gadget.sql")
	var stdout, stderr bytes.Buffer
	if code := run(options{Repo: root, Base: "main", Dir: "db/migrations", Now: clock, Merged: true}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1\nstderr: %s", code, &stderr)
	}
	if !strings.Contains(stderr.String(), "is never renamed") {
		t.Errorf("the merged remedy is missing:\n%s", &stderr)
	}
}

// TestRunWarnsOfAForwardDatedBase: a hand-picked stamp ahead of the clock on
// the base blocks every fresh stamp until it passes, so a clean run says so.
func TestRunWarnsOfAForwardDatedBase(t *testing.T) {
	root, _ := fixtureRepo(t)
	var stdout, stderr bytes.Buffer
	early := time.Date(2026, 1, 2, 8, 0, 0, 0, time.UTC)
	if code := run(options{Repo: root, Base: "main", Dir: "db/migrations", Now: early}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, want 0\nstderr: %s", code, &stderr)
	}
	if !strings.Contains(stdout.String(), "warning: the base's newest migration, 20260102090000, is stamped ahead of the clock") {
		t.Errorf("no forward-dated warning:\n%s", &stdout)
	}
}

// TestRunJudgesTheBaseTipNotTheForkPoint is the case the check exists for: the
// branch was cut, then another migration landed on main. Judged against the
// fork point the branch's migration is newer; against main's tip it is not.
func TestRunJudgesTheBaseTipNotTheForkPoint(t *testing.T) {
	root, dir := fixtureRepo(t)
	touch(t, dir, "20260103090000_gadget.sql")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "the branch's migration")

	git(t, root, "checkout", "-q", "main")
	touch(t, dir, "20260103120000_landed_first.sql")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "another PR merges first")
	git(t, root, "checkout", "-q", "feature")

	var stdout, stderr bytes.Buffer
	if code := run(options{Repo: root, Base: "main", Dir: "db/migrations", Now: clock}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", code, &stdout, &stderr)
	}
	for _, want := range []string{"20260103090000_gadget.sql", "20260103120000_landed_first.sql"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr does not name %s:\n%s", want, &stderr)
		}
	}
}

// TestRunHoldsMergedMigrationsFixed: dbmate runs a migration once, so a change
// to one main already has reaches new databases only, and an upgraded one
// misses it (#3698). A migration the branch adds stays its own to edit, and
// what main gained since the branch left it is not the branch's to answer for.
func TestRunHoldsMergedMigrationsFixed(t *testing.T) {
	const widget, sql = "20260102090000_widget.sql", "-- migrate:up\nselect 1;\n-- migrate:down\n"
	write := func(t *testing.T, dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(sql), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(t *testing.T, root, msg string) {
		t.Helper()
		git(t, root, "add", "-A")
		git(t, root, "commit", "-q", "-m", msg)
	}
	// onMain makes a change on main after the branch left it.
	onMain := func(t *testing.T, root string, change func()) {
		t.Helper()
		git(t, root, "checkout", "-q", "main")
		change()
		commit(t, root, "main moves on")
		git(t, root, "checkout", "-q", "feature")
	}
	for _, tc := range []struct {
		what   string
		change func(t *testing.T, root, dir string)
		merged bool
		code   int
		stderr []string
	}{
		{"an edit, not yet committed", func(t *testing.T, root, dir string) { write(t, dir, widget) }, false, 1, []string{widget + " is already on the base and was edited", "make migration NAME="}},
		{"an edit, committed", func(t *testing.T, root, dir string) { write(t, dir, widget); commit(t, root, "edit") }, false, 1, []string{widget + " is already on the base and was edited"}},
		{"a delete", func(t *testing.T, root, dir string) { git(t, root, "rm", "-q", "db/migrations/"+widget) }, false, 1, []string{widget + " is already on the base and was deleted or renamed"}},
		{"a rename", func(t *testing.T, root, dir string) {
			git(t, root, "mv", "db/migrations/"+widget, "db/migrations/20260103090000_widget.sql")
		}, false, 1, []string{widget + " is already on the base and was deleted or renamed"}},
		{"an edit found after the merge", func(t *testing.T, root, dir string) { write(t, dir, widget); commit(t, root, "edit") }, true, 1, []string{widget + " is already on the base and was edited", "is never renamed"}},
		{"the branch's own migration, edited", func(t *testing.T, root, dir string) {
			touch(t, dir, "20260103090000_gadget.sql")
			commit(t, root, "add")
			write(t, dir, "20260103090000_gadget.sql")
		}, false, 0, nil},
		{"a branch behind main", func(t *testing.T, root, dir string) {
			onMain(t, root, func() { touch(t, dir, "20260103090000_landed.sql") })
		}, false, 0, nil},
		{"an edit on main the branch has not taken", func(t *testing.T, root, dir string) {
			onMain(t, root, func() { write(t, dir, widget) })
		}, false, 0, nil},
		{"a file the branch adds under a name main took with other contents", func(t *testing.T, root, dir string) {
			onMain(t, root, func() { touch(t, dir, "20260103090000_gadget.sql") })
			write(t, dir, "20260103090000_gadget.sql")
		}, false, 1, []string{"20260103090000_gadget.sql is already on the base and was edited"}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			root, dir := fixtureRepo(t)
			tc.change(t, root, dir)
			var stdout, stderr bytes.Buffer
			if code := run(options{Repo: root, Base: "main", Dir: "db/migrations", Now: clock, Merged: tc.merged}, &stdout, &stderr); code != tc.code {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, tc.code, &stdout, &stderr)
			}
			for _, want := range tc.stderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr does not say %q:\n%s", want, &stderr)
				}
			}
		})
	}
}

// TestRunNeedsTheForkPoint: a checkout one commit deep cannot tell a migration
// the branch deleted from one main gained since, so it is a usage error.
func TestRunNeedsTheForkPoint(t *testing.T) {
	root, _ := fixtureRepo(t)
	git(t, root, "checkout", "-q", "--orphan", "unrelated")
	git(t, root, "commit", "-q", "-m", "no history in common")
	var stdout, stderr bytes.Buffer
	if code := run(options{Repo: root, Base: "main", Dir: "db/migrations", Now: clock}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2\nstdout: %s\nstderr: %s", code, &stdout, &stderr)
	}
	if !strings.Contains(stderr.String(), "no commit in common") {
		t.Errorf("stderr does not name the missing history:\n%s", &stderr)
	}
}
