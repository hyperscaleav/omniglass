## platform-stamp-without-check (fixed; found by the #417 review)

- **Cue:** a route registered with `a.platformGated(...)` (or `conditionalGated`) whose handler
  calls neither `requirePlatform` nor `canPlatform`, the two that ask for `platform:<action>` from
  a grant over the whole install (ADR-4209). `allows(ctx, "platform", ...)` gives the same answer for
  a change (ADR-4229), but the guard test below looks for those two names, so use them.
- **Failure:** `platformGated` only stamps `x-omniglass-platform-permission` on the operation for
  the spec and the console; it enforces nothing. The spec, the CLI help and the docs all claim the
  second permission, while any caller holding the primary one passes. The first `setRetention`
  routes let the seeded Operator role (a type's update permission, no `platform:*`) set a shipped
  type's retention to one day, which the next pass would act on.
- **Fix:** enforce in the handler (`if err := a.requirePlatform(ctx, "update"); err != nil`),
  test a caller who holds the primary permission but not the platform one, and keep the class
  closed with the source guard `TestEveryPlatformStampedRouteEnforcesIt`
  (`internal/api/platform_stamp_guard_test.go`) and with
  `TestPlatformWriteNeedsAWholeInstallGrant`, which drives every stamped route from the spec.
