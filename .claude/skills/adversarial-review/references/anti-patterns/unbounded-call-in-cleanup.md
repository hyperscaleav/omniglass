## unbounded-call-in-cleanup (live; found in #3302)

- **Cue:** I/O under `context.Background()` (or a context with no deadline) inside a `defer`, a
  `Stop`/`Close`/`Shutdown` path, or a goroutine that a shutdown waits on (a clock job's `Run`, a
  sweep loop joined by a `WaitGroup`). Grep a diff for `context.Background()` near `defer`,
  `conn.Exec(`/`Query(`/`Close(` in a deferred closure, and a `Wait()` in a shutdown path whose
  goroutine passes `context.Background()` into the store.
- **Failure:** the work being cleaned up after was cancelled because a dependency is unreachable,
  so the cleanup talks to that same dependency with nothing to end it. A database cut off at the
  network (no reset, no error, only silence) never answers; the call blocks for a TCP timeout or
  forever, and whatever waits on it waits too: a shutdown, a pool connection, a lease. Found in
  #3302: sample retention's `DropMetricPartitions` deferred `reset lock_timeout` on
  `context.Background()`; the clock's `Stop` waits for its running job, so `Server.Shutdown` never
  returned. The settlement sweep had the same shape (its query ran under `context.Background()`
  in a goroutine `Shutdown` joins).
- **Fix:** give the cleanup its own short deadline, and on failure close or discard the resource
  rather than return it (a connection whose reset failed is closed so the pool drops it). A loop
  that a shutdown joins derives its context from the stop signal and bounds each pass. Test it
  with `internal/nettest` `Relay.Blackhole(true)`: the call under test must return within a
  bound and leave nothing reusable half-reset.
