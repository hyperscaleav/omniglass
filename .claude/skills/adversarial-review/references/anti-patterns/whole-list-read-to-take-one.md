## whole-list-read-to-take-one (fixed; found after PR #3727)

- **Cue:** a loop that asks for the next item to work on (`where due ... order by ... limit 1`),
  works on it, and asks again. Or a statement in a loop that finds its row by a column no index
  leads with.
- **Failure:** each turn reads and sorts everything still waiting, so the work grows with the square
  of the list. Ending 5,000 expired snoozes took 24 s, 36 times as long as 500. Review passed it,
  because one short transaction per item is allowed and nobody asked what each one read.
- **Fix:** read the list once, in order and up to a limit, then take each item by its key in its own
  transaction (`for update skip locked` on that key), and skip one that is gone or held
  (`EndExpiredSnoozes` in `internal/storage/alarm_snooze.go`). Hold it with `querycost.Check`
  (`internal/storage/query_cost_test.go`): `make query-cost` fails a statement that runs once per
  item and reads more on every run, whatever reason it gives for running per item.
