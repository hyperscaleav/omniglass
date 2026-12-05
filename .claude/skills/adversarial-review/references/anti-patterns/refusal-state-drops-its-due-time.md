## refusal-state-drops-its-due-time (fixed; found reviewing #3103)

- **Cue:** a recompute scheduled by a due time recorded with each outcome (`window_due_at`), and an
  outcome path (a refusal, an error, an early return) that records the outcome without one, while
  what would lift the refusal (a setting raised, an owner moved, a binding deleted) marks no work.
- **Failure:** the refusal writes a null due time, so the tick never comes back. Raising retention
  again, or moving the owner under a valid default window, leaves the state an error indefinitely,
  until some unrelated sample or rule write happens to mark it; the docs' promise that the figure
  returns within a minute is false.
- **Fix:** every outcome of a scheduled recompute carries its next due time, the refusal included
  (a refused fold is due on the refresh, `reduceWith`, internal/storage/calc_eval.go), and the test
  lifts the refusal with no write that marks and expects the value back on the due time alone
  (`TestCalcFoldRefusalStaysDue`).
