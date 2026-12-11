## cascade-guard-on-a-snapshot-a-sibling-write-changes (fixed; found by the #3514 review)

- **Cue:** a check on a write that is judged from a before and after snapshot of a cascaded value
  (where an endpoint is collected, who inherits a binding), taken in a READ COMMITTED transaction,
  while a different write path changes an input of the same cascade (a binding, a parent, a
  location) without waiting for it.
- **Failure:** a role with `location:update` and `component:move` but no `secret:bind` runs a
  binding write and a component move at once. The binding does not see the component under the
  location yet, the move does not see the binding yet, so each finds nothing that moved a secret
  and both commit. The component's credential then rides the new outpost's worklist, checked by
  neither, though either write alone is a 403.
- **Fix:** every write that can change the cascade's answer takes one transaction-scoped advisory
  lock before its first read of it, so the second write reads what the first committed
  (`lockPlacementWrite`, internal/storage/outpost_binding.go: the label lock, then the
  `placement/write` key, ahead of any row lock). Pin it with a test that holds the first write open
  after its snapshots and shows the second does not finish until the first commits and then takes
  the refusal (`TestTwoPlacementWritesCannotBothPassTheSecretGuard`). A new writer of any input of
  the cascade joins the same lock.
