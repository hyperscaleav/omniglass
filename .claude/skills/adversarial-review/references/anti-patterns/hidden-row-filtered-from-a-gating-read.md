## hidden-row-filtered-from-a-gating-read (fixed; found by the #3513 review)

- **Cue:** a row is hidden from operators by filtering it out of a shared read projection (a name
  that reads as nil), while a caller of that projection branches on the filtered field being empty to
  decide that nothing holds the thing.
- **Failure:** the built-in `_server` outpost hid its name from the endpoint read, so
  `PlanEndpointRun` saw no outpost on every endpoint the server collects and refused run now with
  "placed on no outpost" (#3513).
- **Fix:** hide the row where it is shown, not in the shared projection, and decide gates through the
  resolver the write path uses (`collectorSQL`, `CollectorOf`). When adding a filter to a shared
  projection, grep every caller for a nil or empty test on the filtered field
  (`TestPlanEndpointRun`).
