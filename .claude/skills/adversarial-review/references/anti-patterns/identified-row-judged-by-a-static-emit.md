## identified-row-judged-by-a-static-emit (fixed; found reviewing #2865)

- **Cue:** a new way for a driver to name an instance (an identified table's row, a fanned row
  carrying its instance) lands rows while the liveness check every owner-level read applies
  (`liveInstanceSQL`, `driverEmitsSQL` in internal/storage/instance_values.go) still knows only the
  older ways (a static `key[instance]` emit, a table row with a complete read on the poll's own
  component). A test that reads the raw landed rows, or a harness endpoint with no driver (which the
  check treats as always live), hides it.
- **Failure:** the rows land and no owner-level read ever shows them: the properties read, the
  reconciled worst case, calc inputs and every other reader drop the key, so a feature that writes
  instances reads as empty everywhere an operator looks.
- **Fix:** give the new row its liveness rule in the one predicate (`driverEmitsSQL`: an identified
  table's row is live while its poll emits the bare key), and pin it through an owner-level read with
  the real driver attached (`TestAnIdentifiedRowIsLiveToTheOwnersReads` in internal/bus).
