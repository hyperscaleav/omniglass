// Command perfab is `make perf-ab` (#3589): it builds the evaluation bench at
// two git refs, runs each at the fixed points of internal/perfab on a
// throwaway local Postgres, and writes a side-by-side report (markdown) and
// the raw bench JSON. Runs alternate between the refs (base, head, base, head)
// so a slow drift of the host falls on both. A diagnostic, never a gate.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
	"github.com/hyperscaleav/omniglass/internal/perfab"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "perf-ab:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		base    = flag.String("base", "origin/main", "git ref of the build to compare against")
		head    = flag.String("head", "HEAD", "git ref of the build under test")
		repeats = flag.Int("repeats", perfab.DefaultRepeats, "runs of each ref; the spread between them gives the noise interval (1: none)")
		warmup  = flag.Duration("warmup", perfab.Warmup, "unmeasured warm-up of each point (shorten for a smoke run)")
		steady  = flag.Duration("duration", perfab.Steady, "measured window of each point (shorten for a smoke run)")
		points  = flag.String("steps", perfab.PointsArg(perfab.Points), "fleet sizes in systems, comma-separated, ascending (the fixed points; change only to smoke-test)")
		correct = flag.Bool("correctness", true, "also run the bench once a ref on the simulated clock at the small point, to check production's outcomes against the reference evaluator (about a minute a ref)")
		baseRep = flag.String("base-reports", "", "compare only: comma-separated raw bench reports of the base ref; with -head-reports, rebuilds the report from them and runs nothing")
		headRep = flag.String("head-reports", "", "compare only: comma-separated raw bench reports of the head ref")
		baseCor = flag.String("base-correctness", "", "compare only: the base ref's correctness report, optional")
		headCor = flag.String("head-correctness", "", "compare only: the head ref's correctness report, optional")
		outDir  = flag.String("out", "bin/perf-ab", "directory for the report and the raw JSON")
	)
	flag.Parse()
	if *repeats < 1 {
		return errors.New("-repeats must be at least 1")
	}
	if *baseRep != "" || *headRep != "" {
		set := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
		return compareOnly(reportLabel(*base, "base", set["base"]), reportLabel(*head, "head", set["head"]),
			*baseRep, *headRep, *baseCor, *headCor, *outDir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	absOut, err := filepath.Abs(*outDir)
	if err != nil {
		return err
	}
	bins := map[string]string{}
	// Registered before the builds, so a binary is removed on every exit.
	defer func() {
		for _, bin := range bins {
			_ = os.Remove(bin)
		}
	}()
	for _, label := range []string{"base", "head"} {
		ref := *base
		if label == "head" {
			ref = *head
		}
		bins[label] = filepath.Join(absOut, "evalbench-"+label+"-"+strconv.FormatInt(time.Now().Unix(), 10))
		if err := build(ctx, ref, bins[label]); err != nil {
			return err
		}
	}
	runs := map[string]*perfab.Run{"base": {Ref: *base}, "head": {Ref: *head}}
	for i := 1; i <= *repeats; i++ {
		for _, label := range []string{"base", "head"} {
			raw := filepath.Join(absOut, fmt.Sprintf("%s-%d.json", label, i))
			fmt.Printf("run %d of %d: %s (%s)\n", i, *repeats, label, runs[label].Ref)
			args := []string{
				"-scenario", perfab.Scenario, "-standard", perfab.Standard,
				"-candidates", "production", "-replicas", "1", "-burst", "0",
				"-warmup", warmup.String(), "-duration", steady.String(),
				"-capacity-steps", *points, "-out", raw,
			}
			// A file left by an earlier invocation must never be read as this run's.
			if err := os.Remove(raw); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			cmd := exec.CommandContext(ctx, bins[label], args...)
			cmd.Env = append(os.Environ(), "TESTCONTAINERS_RYUK_DISABLED=true")
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			runErr := cmd.Run()
			if err := ctx.Err(); err != nil {
				return err
			}
			rep, readErr := evalbench.ReadReport(raw)
			if readErr != nil {
				return errors.Join(fmt.Errorf("%s run %d wrote no report", label, i), runErr, readErr)
			}
			if runErr != nil {
				// The bench writes what finished, then exits non-zero: keep it.
				fmt.Fprintf(os.Stderr, "%s run %d ended with an error (its finished points are kept): %v\n", label, i, runErr)
			}
			runs[label].Repeats = append(runs[label].Repeats, rep)
		}
	}
	if *correct {
		for _, label := range []string{"base", "head"} {
			raw := filepath.Join(absOut, label+"-correctness.json")
			fmt.Printf("correctness run: %s (%s)\n", label, runs[label].Ref)
			args := []string{
				"-scenario", perfab.Scenario, "-standard", perfab.Standard,
				"-systems", strconv.Itoa(perfab.CorrectnessSystems), "-clock", "sim", "-speed", "0",
				"-duration", perfab.CorrectnessDuration.String(),
				"-candidates", "per-mark-serial,production", "-out", raw,
			}
			if err := os.Remove(raw); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			cmd := exec.CommandContext(ctx, bins[label], args...)
			cmd.Env = append(os.Environ(), "TESTCONTAINERS_RYUK_DISABLED=true")
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			err := cmd.Run()
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if err != nil {
				return fmt.Errorf("%s correctness run: %w", label, err)
			}
			rep, err := evalbench.ReadReport(raw)
			if err != nil {
				return err
			}
			runs[label].Correctness = append(runs[label].Correctness, rep)
		}
	}
	return write(*runs["base"], *runs["head"], absOut)
}

// write compares the two runs and writes the report and its JSON into dir.
func write(base, head perfab.Run, dir string) error {
	res, err := perfab.Compare(base, head)
	if err != nil {
		return err
	}
	md := perfab.Markdown(res)
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(md), 0o644); err != nil {
		return err
	}
	js, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "comparison.json"), append(js, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Println(md)
	fmt.Printf("report: %s\n", filepath.Join(dir, "report.md"))
	return nil
}

// reportLabel names a side of a compare-only report: the ref given with -base
// or -head, else the side itself, since saved reports carry no ref and the
// flag's default would name a build that was never run.
func reportLabel(ref, side string, set bool) string {
	if set {
		return ref
	}
	return side + " (from saved reports)"
}

// compareOnly rebuilds the report from raw bench reports already on disk.
func compareOnly(base, head, baseRep, headRep, baseCor, headCor, out string) error {
	load := func(ref, list, cor string) (perfab.Run, error) {
		r := perfab.Run{Ref: ref}
		for _, p := range strings.Split(list, ",") {
			rep, err := evalbench.ReadReport(strings.TrimSpace(p))
			if err != nil {
				return r, err
			}
			r.Repeats = append(r.Repeats, rep)
		}
		if cor != "" {
			rep, err := evalbench.ReadReport(cor)
			if err != nil {
				return r, err
			}
			r.Correctness = append(r.Correctness, rep)
		}
		return r, nil
	}
	if baseRep == "" || headRep == "" {
		return errors.New("-base-reports and -head-reports go together")
	}
	b, err := load(base, baseRep, baseCor)
	if err != nil {
		return err
	}
	h, err := load(head, headRep, headCor)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	return write(b, h, abs)
}

// build checks ref out into a throwaway worktree and builds that tree's bench
// to bin. The worktree is removed on every exit, interrupts included (never
// forced: a dirty one stays and is named).
func build(ctx context.Context, ref, bin string) error {
	tree, err := os.MkdirTemp("", "perf-ab-")
	if err != nil {
		return err
	}
	added := false
	defer func() {
		bg := context.Background()
		if added {
			if err := sh(bg, "", "git", "worktree", "remove", tree); err != nil {
				fmt.Fprintf(os.Stderr, "could not remove the worktree %s: %v\n", tree, err)
			}
			return
		}
		_ = os.Remove(tree) // the empty directory, when the checkout never happened
	}()
	if err := sh(ctx, "", "git", "worktree", "add", "--detach", tree, ref); err != nil {
		return fmt.Errorf("check out %s: %w", ref, err)
	}
	added = true
	if err := sh(ctx, tree, "go", "build", "-o", bin, "./cmd/evalbench"); err != nil {
		return fmt.Errorf("build the bench at %s: %w", ref, err)
	}
	return nil
}

func sh(ctx context.Context, dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	return cmd.Run()
}
