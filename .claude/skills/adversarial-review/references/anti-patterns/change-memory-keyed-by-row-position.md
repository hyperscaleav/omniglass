## change-memory-keyed-by-row-position (fixed; found reviewing #2853)

- **Cue:** a per-run change memory, or any per-row state carried from one read to the next, keyed by
  a row's position in the read (`Record`, an array index) where the rows are a table whose members
  come and go (a walked SNMP table, a JSON table poll).
- **Failure:** a row leaving the table shifts every later row's position, so a row is judged against
  the row that held its position last time: an event that changed is suppressed because the previous
  occupant said the same thing, or an unchanged one fires again.
- **Fix:** key by the row's own name, its instance (`occurrenceSlot` in internal/outpost/schedule.go
  keys a table row's occurrence by `Sample.Instance`), and test with a row removed ahead of a changed
  one (`TestATableRowsEventIsRememberedByItsRow`).
