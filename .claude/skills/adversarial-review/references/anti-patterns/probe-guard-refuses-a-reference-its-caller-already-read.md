## probe-guard-refuses-a-reference-its-caller-already-read (live)

- **Cue:** a non-disclosure narrowing (a reference now resolved within read, an unreadable row
  answered as absent) added to a request field that a first-party surface fills from a field of a
  row the caller already reads: a stored `parent_id`, `location_id` or owner the form sends back.
- **Failure:** the guard protects nothing, since reading the row already told the caller the
  reference, and it breaks that surface for every narrow grant whose row points outside its read
  (#3008's first cut: the console's rename Check sends the row's own location, which a system grant
  cannot read, and got a 422 where it got an answer).
- **Fix:** grep `web/src` (and the CLI) for every caller of the route and what fills the field;
  admit a reference that places a row the caller can read (`resolveBucketRef` in
  `internal/storage/scopedcrud.go`), and pin the narrow-grant caller in an e2e
  (`TestARenameCheckOfANarrowGrantStillAnswers`).
