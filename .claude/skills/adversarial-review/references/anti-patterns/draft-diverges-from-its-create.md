## draft-diverges-from-its-create (live)

- **Cue:** a `:renderLabel` draft, a preview or any other read that rehearses a write, with its
  own copy of a gate the write applies (a root rule, a parent scope, a bind's scope), or a diff
  that moves one of the write's gates without touching the draft's.
- **Failure:** the draft serves what the write refuses, previewing a bucket the caller cannot
  write into and disclosing its sibling names (#702, #713), or refuses what the write serves, so
  the form cannot draft a row the caller may create (#3006: a location-scoped grant's root).
- **Fix:** one shared predicate per gate, asked by both the write and its draft
  (`rootPlaceable` and `placeAdmits` in `internal/storage/scopetree.go`, the create's own parent
  resolver in `draftParentID`), and a draft-then-create equality table over the same bodies
  (`TestALocationGrantDraftsTheRootsItsCreateServes`).
