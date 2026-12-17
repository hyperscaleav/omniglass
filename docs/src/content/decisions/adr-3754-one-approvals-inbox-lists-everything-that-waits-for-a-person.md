---
title: "One approvals inbox lists everything that waits for a person"
date: 2026-12-17
status: "Accepted"
summary: "Each kind of thing that waits for a person has its own table and one view lists them all. Approve and reject work on many at once, each in its own transaction, and a person decides only what they could make by hand. The old dependency proposals are gone."
refs: [3754, 3624, 2875]
---

- **Date:** 2026-12-17 | **Status:** Accepted | **Pages:** [approvals](/user-guide/daily-work/approvals/), [relationships](/concepts/fleet/relationships/#proposed-relationships), [core entities](/concepts/fleet/core-entities/)
- **Context:** discovery found a connection on a switch and proposed it, but each kind of proposal had its own
  routes, its own list, and its own words (open, accepted, dismissed). A person had to open each component to
  find what waited, and could not decide ten at once.
- **Decision:** (#3754)
  1. **One table for each kind, and one view over them.** A proposed relationship is a row in
     `relationship_proposal`. The view `approval_item` lists every kind in one shape. A new kind adds its table
     and one entry in a small Go registry (its name, the permission that approves it, how it loads its details,
     and what approve and reject do). A test adds a made-up second kind to prove the seam.
  2. **Three states everywhere:** waiting, approved, rejected. The table, the API, the CLI, the console and the
     docs use the same words.
  3. **`GET /approvals`, `POST /approvals:approve`, `POST /approvals:reject`.** A decision takes 1 to 100 ids.
     Each id is decided in its own transaction and writes its own audit row there. One refusal does not stop the
     rest: the answer lists each id as approved, rejected or refused, with a reason. An id outside the caller's
     read reads as "Not found".
  4. **Who may approve does not change.** Approving a proposal needs what making the relationship by hand needs
     (update on the downstream, and on the upstream what its type says). The route gate is the same as the old
     accept and dismiss routes. Each item says whether the caller may, and what it lacks.
  5. **The dependency proposals end.** Every `dependency_proposal` row became one `relationship_proposal` row
     with the same ends and `proposed_at`. The old table is dropped, and its routes, CLI and docs are removed.
     The panel on a component page reads the same list and decides through the same routes.
- **Rejected:** one table for every kind with a JSON details column: it cannot hold real foreign keys, so a
  deleted component would leave stale rows. Keyset paging: a person pages by hand through a short list, and
  limit and offset keep the filter and the count simple.
