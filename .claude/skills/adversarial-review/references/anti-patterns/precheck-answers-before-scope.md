## precheck-answers-before-scope (fixed; found by the #3281 review, fixed by #3433)

- **Cue:** a check that reads install-wide state (a capacity forecast, a quota, a count of rows
  across the fleet) runs in a write's handler before the write's own scope check, and its answer
  (a warning, a refusal body) carries figures from that state.
- **Failure:** a caller with a narrow grant (`system:create` at one location) gets a 409 with the
  install's system count where a scope 403 is due, and every allowed write hands back the whole
  install's queue figures, which only a fleet-wide `platform:read` may read.
- **Fix:** run the write as a dry run first (`storage.WithDryRun`, so its own Gateway path decides
  scope, never a second copy of the rule), then the check, then the write (`admitted`,
  internal/api/admission.go); and give the figures only to a caller who may read them, the rest
  a bare answer (`warningsOf`, `planLimitRefusal`). Pinned by
  `TestAdmissionScopeRefusesBeforeThePlanLimit` and its siblings in
  internal/api/capacity_admission_scope_e2e_test.go.
