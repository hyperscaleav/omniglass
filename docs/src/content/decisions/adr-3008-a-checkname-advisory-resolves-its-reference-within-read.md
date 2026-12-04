---
title: "A checkName advisory resolves its reference within read"
date: 2026-12-02
status: "Folded into [Identity and access](/concepts/access/identity-access/)"
summary: "The three :checkName advisories serve a create form only and resolve the parent, and a component's or system's location, strictly within the caller's read scope on that reference's tier, so a reference outside read answers what a reference to nothing answers; availability stays bucket-wide. A rename form checks its name with :rename and validate_only, which writes nothing."
refs: [3008, 1964, 1343, 627]
---

- **Date:** 2026-12-02 | **Status:** Folded into [Identity and access](/concepts/access/identity-access/) | **Pages:** [identity and access](/concepts/access/identity-access/#the-three-way-status-split), [API](/developer/architecture/api/)
- **Decision:** (#3008) `ComponentNameTaken`, `SystemNameTaken` and `LocationNameTaken` resolve the
  reference that selects the bucket through `resolvePlacementRef`: the parent within the tier's own
  `<resource>:read`, the location within `location:read`. Unreadable and nonexistent are one answer,
  byte for byte: 404 for a parent, the placement bind's 422 for a location, as a reference to nothing
  already answered. The advisories serve a create form only. A rename form checks its name with
  the rename itself: `:rename` on components, systems, locations and user groups takes
  `validate_only`, which runs every check the rename runs (the row resolved in the rename's read and
  rename scopes, the name's shape, the unique index) inside the rename's transaction and rolls it
  back, so it answers exactly as the rename would, writes nothing, audit row included, and never
  names the row's placement. An ambiguous name is judged within read, so its candidates are rows the caller can
  read and are named. Whether the name is free stays a question about the whole bucket: a sibling the
  caller cannot read still takes it, because the unique constraint the advisory predicts does.
- **Context:** #627 made the advisories scope-blind on purpose, so availability matched the bucket
  asked about rather than the caller's grant, and the reference rode along with the bucket. That left
  the advisory as the probe ADR-1343 and ADR-1964 closed on the creates, drafts and moves: any holder
  of `<resource>:update` learned whether a parent outside its read existed (200 against 404), and by
  asking about child names, which names sat under it. The bucket and the reference are two questions;
  only the reference is a read.
- **Not chosen:** admitting a reference the caller cannot read when it places a row the caller can
  read, so the console's rename check (which sent the row's own stored parent or location) kept
  answering for a grant on that row alone. It disclosed nothing new, but it made the advisory's
  answer depend on rows the request never named; the rename's own dry run asks the question the
  form actually has, in the permission (`<resource>:rename`) the act it previews takes.
- **Consequences:** A caller asking about a bucket under a parent it cannot read now gets a
  not-found where it got an answer. The console's rename Check moves from `:checkName` to `:rename`
  with `validate_only`, gated `<resource>:rename` where it was `<resource>:update`, the permission the
  rename it previews already needs. The root bucket names no reference and is unchanged.
