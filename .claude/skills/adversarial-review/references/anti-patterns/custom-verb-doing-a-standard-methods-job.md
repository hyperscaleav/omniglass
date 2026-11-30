## custom-verb-doing-a-standard-methods-job (live)

- **Cue:** a new `:verb` route that removes, restores or reads back what a standard method or an
  existing verb already covers: an `:archive`, `:end`, `:remove`, `:hardDelete`, `:destroy` or
  `:erase` that takes a resource away, a `:restore` that brings a deleted one back, a `DELETE ?force`
  beside a soft `DELETE`. Check the verb against the ones already in `api/openapi.json`
  (`jq -r '.paths | keys[]' api/openapi.json | grep -o ':[A-Za-z]*$' | sort -u`) before accepting it.
- **Failure:** the API grows a second spelling for one act, and every client has to learn which
  resource spells it which way. #2910 first shipped the instance end as `POST
  .../instances/{instance}:end` beside `DELETE /components/{name}/alarms/{id}`, which already soft
  deletes; a script that soft deletes with `DELETE` everywhere missed the instance, and an agent
  reading the spec could not tell `:end` from `:archive` from `DELETE`. It was rejected in review and
  became a soft `DELETE` (ADR-2916).
- **Fix:** removal is the standard `DELETE`, declared soft or hard with `removes(kind, op)`
  (`internal/api/removal.go`); restore is `:undelete`; permanent removal is `:purge`, only beside a
  soft `DELETE`. `TestEveryRemovalFollowsTheVocabulary` (`internal/api/removal_guard_internal_test.go`)
  fails the declared kinds and the removal synonyms it lists; a synonym outside its lists, a `force`
  field in a request body, or a verb that duplicates another job (a rename, a reset) is this
  reviewer's to catch.
