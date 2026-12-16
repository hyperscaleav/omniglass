## invariant-rules-only-new-writes (fixed; found building #1100)

- **Cue:** a write-side invariant (a refusal at the gateway, a declaration-point check) shipped over
  tables and stored declarations that already hold rows written without it, with nothing re-reading
  those rows against it.
- **Failure:** the invariant rules only what is written next. A row an earlier release let any writer
  land keeps acting where it is read (a control read still takes it, a forward-dated one stays
  latest), a stored declaration keeps compiling into derived work, and a carried in-memory copy of
  server-delivered state outlives the server withdrawing it.
- **Fix:** hold legacy data where it acts, structurally: mark the provenance the invariant trusts on
  the row and read by the mark (recovering history from an existing audit trail), retire rows the
  invariant refuses into a kept table rather than deleting or flagging them, re-check stored
  declarations where they are delivered and audit them at boot, and make the holder of delivered
  state drop what is no longer delivered (ADR-1100; `keyPin`, internal/storage/endpoints.go;
  `rulingEmits`, internal/storage/legacy_writer.go; `HostKeyPin.Learned`, internal/collection/session.go).
- **Also (#3252):** a check run when a dependent row is written but not when what it depends on
  changes. A binding's override criteria were compiled against the rule's key at bind time only; a
  later edit to the rule's key left an override that no longer compiles holding its component silently.
  Re-check every dependent row in the transaction that changes what it depends on.
- **Also (#3656):** a system's slot override refused a quorum above the slot's capacity, but only
  when the override was written. Lowering the capacity on the declaration later was accepted, so a
  system kept a quorum it could never reach: its `system-incomplete` Warning stayed open for good and
  `component-outage` fired on the first failure. Fixed by refusing, in the declaration's transaction, a capacity below any
  system's quorum override (`quorumOverridesFit`, internal/storage/slot_overrides.go), listing the
  systems as `CapacityShortfall` does (#1216), and by reading capacity `for share` in the override
  write so the two serialize.
