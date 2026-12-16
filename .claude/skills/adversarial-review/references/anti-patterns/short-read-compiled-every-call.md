## short-read-compiled-every-call (fixed; found after PR #3706)

- **Cue:** a statement Postgres prices high (a recursive walk, a join of several growing tables) and
  answers in about a millisecond, run many times: once per item, or on every tick or landing.
- **Failure:** past a cost of 100,000 Postgres compiles (JIT) the statement before it runs it, on
  every call. The root read took about 50 ms a call to compile and 1 ms to run, so telling 5,000
  alarms took 4 min 41 s, and 38 s without the compile. No test on a small fixture shows it: the price
  passes the line only when the tables are large.
- **Fix:** `set local jit = off` in the transaction that runs it, with the reason beside it (`noJIT`
  in `internal/storage/alarm_correlation.go`, and `systemPrints` in `eval_batch.go`). The compile
  time column of `make query-cost` shows it.
