## hidden-row-filtered-from-a-gating-read (history: the #3513 review found it, and the hidden row was then removed)

- **Cue:** a row is hidden from operators by filtering it out of a shared read projection (a name
  that reads as nil), while a caller of that projection branches on the filtered field being empty to
  decide that nothing holds the thing. The same hiding has a second face: a query that reads the
  table the hidden row lives in with no condition on the hidden flag (`from outpost` with no
  `built_in`), so the row shows up where an operator or a measurement counts "the outposts".
- **Failure:** the first #3513 build gave the server a hidden `_server` outpost row, which hid its name from the endpoint read, so
  `PlanEndpointRun` saw no outpost on every endpoint the server collects and refused run now with
  "placed on no outpost" (#3513).
- **Fix:** hide the row where it is shown, not in the shared projection, and decide gates through the
  resolver the write path uses (the server-collection helpers in internal/storage/server_collection.go, and `CollectorOf`). When adding a filter to a shared
  projection, grep every caller for a nil or empty test on the filtered field
  (`TestPlanEndpointRun`). For the second face, grep every read of the table
  (`grep -nE "from (public\.)?outpost\b|join (public\.)?outpost\b"`) and sort each into routing
  (keeps the row) or "the outposts" (leaves it out on purpose, not because the row happens to have
  no component or heartbeat); the #3513 sweep found the check-in age, command queue health, the
  platform pipeline, the sim reads, the closed-loop targets and the lab's per-outpost reads naming
  `_server` (`TestPlatformReadsNeverListTheServerAsAnOutpost`). The slice then dropped the row, so the failure cannot recur for the server; the cue still applies to any future hidden row.
