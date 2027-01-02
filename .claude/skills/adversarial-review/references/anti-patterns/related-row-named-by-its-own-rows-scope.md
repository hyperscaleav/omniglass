## related-row-named-by-its-own-rows-scope (fixed for the component, system and location rows, the fleet view, search, the fleet alarm queue and the effective cascades, #3040; found by #3040's inventory)

- **Cue:** a response field that names another row beside the row it serves (a component's
  `system`, `location` or `parent`, a system's `location` or `parent`, a cascade band's `owner_name`,
  each with its `_id`), filled from a column or subquery of the served row's own query, so the only
  scope that ran is the served row's tier.
- **Failure:** a grant that admits the row but not the row it names (a component `self` grant, a
  system grant, a location grant under an unreadable parent) reads the name and id of a system,
  location or parent that `GET` on it answers 404 for.
- **Not a finding (ADR-3869):** a component's or a system's own fields, and what touched it (an alarm's
  cause, a value's source, a command's sender), name a row the reader cannot open by its name and label
  alone. An id, or any other field of that row beside the two, is the finding.
- **Fix:** narrow the named rows to the caller's own read on their tier before the body leaves the
  API: `relatedReadsFor` and the `componentBody`, `systemBody`, `locationBody` and `keepOwner`
  helpers (internal/api/related.go), one batched `InScopeIDs` per tier, and `NameRef`
  (internal/api/name_ref.go) for a name-only reference. A new response that names a
  related row goes through them, and `TestNoReadNamesARowItsReaderCannotOpen` sweeps every GET
  route with three narrow readers to catch one that does not. The dotted address (`path`) is the
  row's own address and is exempt pending the architect's ruling on #3040.
- **Instance (#3172):** a calc rule's state and preview error named the binding a default window
  resolved from ("from the location hq-campus's calc-window"), read by whoever may read the rule's
  owner. Fixed by naming the rung alone ("from a location's calc-window"); the sweep now reads the
  calc rule state and posts a preview with a default window bound on a hidden location.
