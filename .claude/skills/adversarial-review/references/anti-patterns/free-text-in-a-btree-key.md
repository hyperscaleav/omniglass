## free-text-in-a-btree-key (fixed; found reviewing #3169)

- **Cue:** a primary key, unique constraint or btree index that includes an unbounded text or
  jsonb column an operator, device or driver supplies (a property value, a label, a message), on a
  table a background pass writes.
- **Failure:** a btree entry holds at most about 2,700 bytes after compression. One value past it,
  say an incompressible 6 KB string a device reports, fails every insert of its row with "index
  row size exceeds btree maximum". When the writer is a pass that moves a mark only after the
  write commits, the pass fails on the same hour forever, the mark stops, and whatever waits on
  the mark stalls with it. The time-in-state rollup's draft keyed on the value's text: the fold of
  that hour would have failed every pass, and the property prune, held at the rollup's mark,
  would have stopped all property retention.
- **Fix:** key on a fixed-size digest of the text (`sha256(convert_to(value, 'UTF8'))` in the key,
  the text a plain column), and test with an incompressible value past the limit (random hex, not
  a repeated character, which compresses under it). Where a mark holds anything else back, bound
  how far it may (`stateHoldMax` in `internal/storage/property_state_trend.go`), so one stuck
  write delays what waits on it but never stops it for good.
