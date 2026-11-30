---
title: "One removal vocabulary: DELETE soft or hard, :undelete and :purge, declared on every route"
date: 2026-11-30
status: Accepted
summary: "Removal has one verb per kind, after AIP-164 and AIP-165. The standard `DELETE` removes, soft where the row is kept and hard where it is not; `:undelete` brings a soft-deleted resource back; the custom method `:purge` removes a soft-deleted resource permanently. A custom verb never does a standard method's job. Every route declares its removal kind (soft, hard or purge) at registration, published as `x-removal` and in the API reference, and a guard enforces four rules over every operation. Users gain `DELETE` and `:undelete` (`:archive` and `:restore` stay as deprecated aliases); component types' fork undo becomes `:restoreDefaults` (`:restore` stays as a deprecated alias)"
refs: [2916, 2910]
---

- **Date:** 2026-11-30 | **Status:** Accepted | **Pages:** [API](/architecture/api/), [identity and access](/architecture/identity-access/), [core entities](/architecture/core-entities/), [users](/admin/users/), [the API for developers](/developer/api/)
- **Decision:** soft delete is the standard `DELETE`, restore is `:undelete` (AIP-164), and permanent
  removal is the custom method `:purge` (AIP-165's verb). A custom verb never does a standard method's
  job: an `:archive`, an `:end` or a `:remove` that removes a resource is a `DELETE`. The precedents
  are `DELETE /components/{name}/alarms/{id}` (the alarm is cleared and its row kept) and
  `DELETE /components/{name}/instances/{instance}` (the instance is ended and its row kept). Each route
  declares its removal kind where it is registered (`removes(kind, op)` in `internal/api`), the kind
  lands in OpenAPI as `x-removal: soft | hard | purge` and in the operation's description, which the
  API reference, the CLI help and the MCP tool text print. `TestEveryRemovalFollowsTheVocabulary`
  holds four rules over every operation, each with a red case of its own on a synthetic spec:
  1. an operation declaring purge is the custom method `:purge` on its resource, and nothing else
     removes permanently (no `DELETE ?force`, no `:hardDelete`, `:destroy` or `:erase`);
  2. `:purge`, and its inverse `:undelete`, exist only on a resource whose `DELETE` is declared soft;
  3. a hard (or soft) removal is only ever the standard `DELETE`, never a custom verb;
  4. every `DELETE` declares soft or hard.

  On users, `DELETE /users/{id}` soft-deletes (archived, inactive, hidden from lists unless
  `include_archived` is asked for), `:undelete` brings the user back and `:purge` stays the permanent
  removal, each with the gate and audit row the route it replaces had (`user:archive`, and
  `user:purge:admin`). On component types, discarding your fork of a shipped row is
  `:restoreDefaults`, the name `/settings:restoreDefaults` already uses, because nothing was deleted.
  The released `POST /users/{id}:archive`, `POST /users/{id}:restore` and
  `POST /component-types/{id}:restore` stay as working aliases marked `deprecated: true`, each naming
  its replacement in `x-replaced-by` and its description; retiring them is a later release's call.
- **Context:** the instance end of #2910 first shipped as a custom `:end` beside the API's soft
  `DELETE`s and was reworked into a `DELETE` in review, the third spelling of a soft delete the API
  had grown (`DELETE` on alarms, `:archive` on users, `:end`). Nothing told a contributor which verb a
  removal takes, nor told a client which `DELETE`s keep the row. Declaring the kind at registration
  makes the reference say it without a hand-kept table (generate first), and the guard turns the rule
  into a failing test at the route that breaks it rather than a review comment. Location types keep
  their `:restore` for now: it is the same fork undo as component types', outside #2916's approved
  scope.
