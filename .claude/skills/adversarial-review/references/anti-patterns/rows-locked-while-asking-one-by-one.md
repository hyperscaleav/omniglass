## rows-locked-while-asking-one-by-one (fixed; found after PR #3706)

- **Cue:** a loop that locks a row (`for update`, `for no key update`), runs a read to decide about
  it, writes it, and goes to the next, all in one transaction.
- **Failure:** the reads add up and every row stays locked until the last one. Checking the alarms
  below a removed relationship took 3 min 47 s for 5,000 alarms, and a clear of any of them waited
  the whole time.
- **Fix:** read every item in one statement with no lock, decide in memory (a pure function), then
  lock and write the ones that change in one statement, only where each row still reads as it did.
  Skip a row another transaction holds and come back to it (`recheckRoots` and `moveRoots` in
  `internal/storage/alarm_correlation.go`; `correlate.Recheck` is the pure half). Hold it with
  `querycost.Check` (`internal/storage/query_cost_test.go`).
