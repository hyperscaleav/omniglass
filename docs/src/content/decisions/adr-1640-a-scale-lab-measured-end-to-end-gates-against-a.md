---
title: "A scale lab measured end to end gates against a committed baseline"
date: 2026-11-10
status: "Accepted"
summary: "Amends ADR-0094: `make perf-check SIZE=ci|laptop` (`omniglass lab perf check`) measures N throwaway scale labs of a named size (corporate at 300 for ci, 1000 for laptop; 2 min warm-up, a 5 min window that is a whole multiple of every poll interval) and fails when a figure regressed past the size's committed, generated baseline. Exact figures (closed-loop gaps, ingest lag not measured, redeliveries, delivery loss per hop and kind) must be 0; host-independent counts gate on any host; host-dependent times and usage gate only on the baseline's host fingerprint and read reported elsewhere. A gated figure is the median of the runs and fails only past its tolerance and past the baseline's and the runs' combined spread; runs spread past the tolerance read noisy. CI runs it opt in on the run:perf label, never as a required check; micro-benchmarks stay diagnostic"
refs: [1640, 1639, 1641, 1632, 1695, 1719, 1662, 1749, 1750, 1751]
---

- **Date:** 2026-11-10 | **Status:** Accepted; a ceiling class and a growing backlog added by [ADR-1896.2](/developer/architecture/decisions/adr-1896-2/); **Amended (#4155):** the endpoint latency figure now times Omniglass's polls, and a reported class holds the simulator's answer time ([ADR-4155](/developer/architecture/decisions/adr-4155/)) | **Pages:** [test-driven](/contributing/test-driven/), [lab](/developer/contributing/lab/measuring/#checking-against-the-baseline), [labels](/contributing/labels/)
- **Decision:** (#1640; amends
  [ADR-0094](/developer/architecture/decisions/adr-0094/), and
  extends [ADR-1277](/developer/architecture/decisions/adr-1277/).)
  A whole scale lab, measured end to end, becomes a sixth performance instrument and the fourth that
  gates. `omniglass lab perf check` (`internal/cli/labperf.go`) brings up `--runs` throwaway labs of a
  named size one after another, measures each with `lab measure`'s own `MeasureScale`, and compares them
  with the size's baseline under `internal/labfootprint/baseline/` through one pure function,
  `ComparePerf` (`internal/labfootprint/perfgate.go`). Go micro-benchmarks (`make bench`, `bench-sim`,
  `compress-bench`) stay diagnostic under ADR-0094, unchanged.
  1. **ADR-0094's three refusals, answered in turn.**
     - *No CI job and no merge gate on a duration.* A CI job exists (`.github/workflows/perf.yml`), but it
       runs only on the `run:perf` label or a dispatch, skips fork PRs, and is never a required check.
       Whether it ever gates a merge is a later decision, once a record of its noise exists.
     - *No stored baseline: a number from a different machine on a different day.* A stored baseline
       exists, but it is generated (`lab perf baseline`, never by hand), per host class, and carries its
       host's fingerprint (CPU model, logical cores, memory). A time or a usage figure gates only on the
       host that fingerprint names; on any other it reads `reported` and gates nothing. The counts it
       holds do not depend on the machine, and gate everywhere.
     - *No timing assertion anywhere.* Still none in a test or a benchmark. The times the gate compares
       are medians of whole runs against the spread of those runs and of the baseline's, never one run
       against a threshold, and only on the host the baseline was measured on.
  2. **Three classes, one table each, extended by adding a row.** `exactFamilies` and `gatedFamilies`
     in `perfgate.go` are the tables; the docs render them (`docs/src/generated/perfgate.json`, written
     by `make gen`). A new figure is one row and its reader.
     - **Exact:** every closed-loop gap (#1639), `ingest_lag_not_measured`, `redeliveries`, each telemetry
       kind's `delivery_loss` per hop (#1641), and `delivery_unsettled_boots`; a failed loss row names its
       kind, hop and cause, and an unsettled boot is named (#1695). Each must be 0, whatever the
       baseline holds; a baseline whose runs read otherwise is refused. A figure that was not read is not
       a 0: a closed loop with no node answering, or a delivery read with no kind carrying items, fails.
     - **Host-independent:** metric rows a minute per system (2 percent, either way, since fewer rows is
       lost work), property rows a minute per system (25 percent, either way), database bytes a day per
       system (15 percent; both set from measured spreads, below), WAL bytes per sample
       (10 percent, provisional, below), samples per batch (5 percent, either way).
     - **Host-dependent:** endpoint latency p95 per protocol (20 percent), ingest lag p95 (20 percent),
       server millicores and working set (15 percent), fleet view p95 (20 percent). Each fails only on its
       worse side.
     **Amended (#4155):** there are now five classes: a ceiling class
     ([ADR-1896.2](/developer/architecture/decisions/adr-1896-2/)) and a reported class that never gates.
     The endpoint latency p95 per protocol listed above is replaced by the p95 of Omniglass's poll runs;
     the simulator's answer time is only reported
     ([ADR-4155](/developer/architecture/decisions/adr-4155/)).
  3. **The noise rule.** Each gated figure is the median of the runs, with its spread (highest less
     lowest) beside it. It **fails** only when the median is past the baseline's by more than the
     tolerance *and* by more than the baseline's spread plus the runs' spread. When the runs' own spread
     exceeds the tolerance it reads **noisy**, never pass: those runs could not have seen a regression of
     that size, and the table prints it first. Noisy does not fail. A figure better than the baseline by
     more than its tolerance reads **improved**, which never fails and asks for a refreshed baseline.
     **Amended (#3142):** a p95 latency figure's tolerance is its percent or 0.02 ms, whichever is more
     (`LatencyFloorMS`), since a percent of a sub-0.1 ms figure is finer than the host can measure.
     The default is three runs. With n = 3 a rank test such as Mann-Whitney cannot reach significance at
     any useful level (its smallest two-sided p for 3 against 3 is 0.1), so the spread rule stands in for
     it: it is the strictest statement three runs can support, and it errs toward not failing.
  4. **A run is clean before any figure is read.** The verdict is **invalid**, and the check exits
     nonzero, when the runs measured another size, window or warm-up than the baseline's; when this
     build's scenario places a different device set (the baseline records a digest of the planned fleet,
     so a catalog change says to regenerate rather than reading as a regression), or a run or the
     baseline records no digest at all; when a node's endpoint
     report reads restarted; or when a device carried an active impairment. Validity names the run it
     failed in.
  5. **The fingerprint is read only where it describes the lab's host.** The runner reads its own CPU,
     cores and memory, so it records them only when the Docker daemon is local (`lab.IsLocal`); a run
     against a remote daemon records no host, and its host-dependent figures read reported. Two hosts
     match on CPU model, cores and memory; the Go version and the image build are recorded for the
     reader and do not decide a match.
  6. **The sizes, and the window.** `ci` is corporate at 300 systems, which a standard GitHub runner
     holds; `laptop` is corporate at 1000. 3000 belongs to #1719. Both warm up for 2 minutes and measure a
     5 minute window, a whole multiple of every interval the scenario's drivers poll at and of the lab
     cadence (2 s, 5 s, 10 s, 30 s, 1 min, 5 min), so every run counts the same whole rounds. A run sets
     no backlog (the retention probe restarts the server) and no system page clients. The issue's first
     guesses (50 and 500) were raised on the architect's ruling; refusing a run measured at another size
     carries #1719's wording, `the run measured dev at 0 systems; the baseline is corporate at 300`.
  7. **WAL per sample's 10 percent is provisional.** It moves with checkpoint timing, which a 5 minute
     window does not hold still. The value is set wider than the counts' until the committed baselines'
     spreads say what it should be; baseline generation refuses a figure whose spread passes its
     tolerance, so a value too tight shows up as a refused baseline, not a muted gate. The first `ci`
     dispatch (#1751) did exactly that for two figures, and both tolerances moved on its three runs'
     spreads. Property rows a minute spread 5.5 percent past their 2: a ci window holds about 90 property
     rows, whose count noise alone is about 10 percent a run, so the tolerance is 25 percent, still tight
     enough to catch a doubling. Database bytes a day spread 7.2 percent past their 5: the database grows
     in allocation steps a 5 minute window does not average out, the same class as WAL, so the tolerance
     is 15 percent. WAL per sample spread 0.7 percent and metric rows 0.6, so their 10 and 2 percent
     stand. The second dispatch (run 42934069932) refused two host-dependent figures whose spreads an
     earlier dispatch had read at 14 percent: the server's working set (57.9, 69.6 and 74.2 MiB, 23
     percent past its 15) and the fleet view p95 (17.5, 14.6 and 12.2 ms, 37 percent past its 20). Here
     the measurement changed, not the tolerance. The working set had been one read at the window's end,
     so each run landed wherever the Go heap's collection cycle happened to be; it is now the median of
     about 30 reads taken across the window, a read every 10 s besides the two ends, for every container
     the report lists, while CPU stays the window's delta. The fleet view p95 had been the nearest-rank
     p95 of 20 reads, which is the second slowest, so one slow read moved it; each size now times 100
     reads, five above the p95. Both change what a run measures, so the `laptop` baseline must be
     generated from a build that carries them.
  8. **The baselines are generated on the host class they gate, and not on a shared host.** The `ci`
     baseline comes from the `perf` workflow's `workflow_dispatch` with `update` set, which uploads
     `corporate-300.ci.json` as an artifact; the `laptop` baseline from `make perf-baseline SIZE=laptop`
     on the architect's laptop. Committing either is the author's act, and a PR that changes a baseline
     file says why in its body (the ship-slice checklist holds it). The slice that built the gate ran on
     a shared build host whose fingerprint gates neither class, so it ships the generator and not the
     files; committing both, with three laptop passes and a labeled CI run, is #1751.
- **Context:** the architect's ask: measuring latency, queue depth and parallelism is how a feature
  push does not "nerf performance" unnoticed. `lab measure` already produced the whole report, but
  nothing compared one run with an earlier one. #1632's `--append` series gives the gate a second input:
  `--samples FILE` reads a sampling run's last N lines in place of fresh labs, with the same rules.
- **Not chosen:**
  - **A gate on one run.** One run's spread is zero, so a single run against a single-run baseline
    cannot tell a regression from the host's noise; the median and the spread are what make the gate
    believed rather than muted.
  - **A tolerance file.** The tolerances are Go next to the comparison, so changing one is a reviewed
    code change.
  - **Seeding the simulator's behaviors from a stable key.** Behaviors seed from each device's id, a
    database UUID, so two builds of a fleet place the same devices (the plan digest locks that) but not
    the same behavior seeds. The counted figures read the poll schedule, not the behaviors, so the gate
    holds without it; a stable seed key is #1749.
  - **Counting a moved impairment.** The runs are refused on an active impairment; a change counter that
    would show one set and cleared inside the window waits on #1662, and the gate reading it is #1750.
