## test-depends-on-the-host-timing (live; from the Dec 9 flake run, #3491)

- **Cue:** a new or changed test that does any of these:
  1. reads the wall clock (`time.Now`, `Date.now`, a real timer) where an injected or fake clock exists;
  2. sleeps or waits a fixed time to let work finish (`time.Sleep`, `setTimeout`, a fixed `Eventually` with no signal);
  3. asserts a latency, duration or tick lag against a fixed limit;
  4. asserts an exact count (statements, calls, retries, ticks) that moves when the host is slow;
  5. depends on time of day, time zone, or a day or midnight boundary without pinning the clock
     (`date_trunc('day', now())`, `AddDate`, a local-zone `Format`);
  6. depends on goroutine, map or row order the test does not control (no `ORDER BY`, a map range, a channel race).
- **Failure:** the test passes on a quiet laptop and fails on a busy runner, in another time zone, or
  near midnight. Each flake blocks the merge queue and erodes trust in the gate. Example:
  `internal/bus/partition_boot_test.go` named a partition from a local-zone day, so it failed in
  every zone but UTC (fixed in #3670).
- **Fix:** name the pattern in the finding, and pick the matching fix:
  1. inject the clock (the fake clock the unit already takes) and advance it by hand;
  2. wait on the condition or signal (a closed channel, a polled predicate with a deadline), never a fixed sleep;
  3. move the timing check to a bench, and assert only the outcome in the test;
  4. assert the property (at least once, never more than N, the final state), not the exact count;
  5. pin the clock, and use `.UTC()` for any day math;
  6. sort the result or compare as a set (`ORDER BY`, sort the keys) before asserting.
