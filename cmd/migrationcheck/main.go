// Command migrationcheck fails when the migrations in a working tree would not
// apply in the order they were written (#1246): two files share a version, or
// a migration the tree adds over a base revision is not newer than the base's
// newest (a branch cut before another migration landed), or is stamped later
// than the clock. It also fails when the tree changed, renamed or deleted a
// migration the base already has (#3698): dbmate runs a migration once, so a
// database that ran it never sees the change. The working tree is read from disk, so a migration `make
// migration` just created counts before it is committed.
//
//	make migration-check                 # against origin/main (fetch it first)
//	make migration-check BASE=<rev>      # against any revision
//
// CI (.github/workflows/migrations.yml) runs it on a pull request against the
// base branch's tip, and on a push to main against the commit before the push.
// Exit: 0 clean, 1 a rule failed, 2 the base or the directory could not be read.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/db"
)

type options struct {
	Repo string    // the repository root; Dir is relative to it
	Base string    // the revision whose migrations the tree is judged against
	Dir  string    // the migrations directory, slash-separated
	Now  time.Time // the clock the not-in-the-future rule reads
	// Merged is set when the tree is already on the branch it merged into (CI's
	// push-to-main backstop): the migration is applied somewhere, so the
	// stamp-a-fresh-one remedy no longer holds and a different one is printed.
	Merged bool
}

func main() {
	base := flag.String("base", "origin/main", "the revision to judge the tree's added migrations against")
	dir := flag.String("dir", "db/migrations", "the migrations directory, relative to the repository root")
	merged := flag.Bool("merged", false, "the tree is already merged (the push-to-main backstop): print the merged remedy, never a rename")
	flag.Parse()
	os.Exit(run(options{Repo: ".", Base: *base, Dir: *dir, Now: time.Now(), Merged: *merged}, os.Stdout, os.Stderr))
}

func run(o options, stdout, stderr io.Writer) int {
	head, err := treeNames(filepath.Join(o.Repo, filepath.FromSlash(o.Dir)))
	if err != nil {
		fmt.Fprintf(stderr, "migrationcheck: %v\n", err)
		return 2
	}
	baseFiles, err := filesAt(o.Repo, o.Base, o.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "migrationcheck: %v\n", err)
		return 2
	}
	forkFiles, err := filesAtFork(o.Repo, o.Base, o.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "migrationcheck: %v\n", err)
		return 2
	}
	treeFiles, err := treeBlobs(o.Repo, o.Dir, head)
	if err != nil {
		fmt.Fprintf(stderr, "migrationcheck: %v\n", err)
		return 2
	}
	base := slices.Sorted(maps.Keys(baseFiles))
	errs := append(db.CheckUnique(head), db.CheckAgainstBase(base, head, o.Now)...)
	errs = append(errs, checkUnchanged(forkFiles, baseFiles, treeFiles)...)
	for _, err := range errs {
		fmt.Fprintf(stderr, "migrationcheck: %v\n", err)
	}
	if len(errs) > 0 {
		if o.Merged {
			fmt.Fprintln(stderr, "migrationcheck: these migrations are already merged, so the remedy above does not apply: a merged migration may be applied somewhere and is never renamed. File an issue; the out-of-order apply is harmless only when the DDL does not depend on the order.")
		}
		return 1
	}
	if top := newest(base); top != "none" && top > o.Now.UTC().Add(db.ClockSkew).Format(db.VersionLayout) {
		fmt.Fprintf(stdout, "migrationcheck: warning: the base's newest migration, %s, is stamped ahead of the clock; no fresh make migration stamp clears the newer-than-base rule until it passes\n", top)
	}
	fmt.Fprintf(stdout, "migrationcheck: %d migrations, %d added over %s (newest there: %s): ok\n",
		len(head), added(base, head), o.Base, newest(base))
	return 0
}

// treeNames lists the .sql files in the working tree's migrations directory,
// the set dbmate would embed.
func treeNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// checkUnchanged reports each migration the base has that the tree changed or
// dropped, every set a file name to its git blob id. A file that matches the
// base or the fork point is as the branch found it. One only the base has landed
// after the branch left, so the branch lacks it and did not delete it.
func checkUnchanged(fork, base, tree map[string]string) []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(base)) {
		was, inFork := fork[name]
		now, inTree := tree[name]
		what := ""
		switch {
		case inTree && now != base[name] && now != was:
			what = "edited"
		case !inTree && inFork:
			what = "deleted or renamed"
		default:
			continue
		}
		errs = append(errs, fmt.Errorf("%s is already on the base and was %s: a database that ran it never sees the change, so restore it and put the change in a new migration (make migration NAME=<name>)", name, what))
	}
	return errs
}

// filesAt is the .sql files the revision holds in dir with their blob ids,
// read from git so the revision needs no checkout of its own.
func filesAt(repo, rev, dir string) (map[string]string, error) {
	out, err := gitOut(repo, "ls-tree", "--full-tree", rev, "--", dir+"/")
	if err != nil {
		return nil, fmt.Errorf("read %s at %s (fetch it first, e.g. git fetch origin main): %w", dir, rev, err)
	}
	files := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		// <mode> <type> <id>\t<path>
		meta, file, ok := strings.Cut(line, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 && strings.HasSuffix(file, ".sql") {
			files[path.Base(file)] = f[2]
		}
	}
	return files, nil
}

// filesAtFork is filesAt the commit the tree's branch left the base at.
func filesAtFork(repo, base, dir string) (map[string]string, error) {
	fork, err := gitOut(repo, "merge-base", base, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("the tree and %s have no commit in common here, so what the branch changed cannot be told (a shallow clone needs its history: git fetch --unshallow): %w", base, err)
	}
	return filesAt(repo, fork, dir)
}

// treeBlobs is the blob id git would give each named file in the working tree.
func treeBlobs(repo, dir string, names []string) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	args := []string{"hash-object", "--"}
	for _, n := range names {
		args = append(args, path.Join(dir, n))
	}
	out, err := gitOut(repo, args...)
	if err != nil {
		return nil, fmt.Errorf("hash the tree's migrations: %w", err)
	}
	ids := strings.Fields(out)
	if len(ids) != len(names) {
		return nil, fmt.Errorf("hash the tree's migrations: %d ids for %d files", len(ids), len(names))
	}
	files := make(map[string]string, len(names))
	for i, n := range names {
		files[n] = ids[i]
	}
	return files, nil
}

// gitOut runs a git command in repo and returns what it printed, or what it
// said went wrong.
func gitOut(repo string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return "", errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

func added(base, head []string) int {
	in := map[string]bool{}
	for _, n := range base {
		in[n] = true
	}
	count := 0
	for _, n := range head {
		if !in[n] {
			count++
		}
	}
	return count
}

func newest(names []string) string {
	top := "none"
	for _, n := range names {
		if v, err := db.Version(n); err == nil && (top == "none" || v > top) {
			top = v
		}
	}
	return top
}
