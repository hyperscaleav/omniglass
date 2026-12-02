---
title: "A checkName advisory resolves its reference within read"
date: 2026-12-02
status: Accepted
summary: "The three :checkName advisories resolve the parent, and a component's or system's location, within the caller's read scope on that reference's tier, so a reference outside read answers what a reference to nothing answers; the availability behind it stays bucket-wide, counting rows the caller cannot read."
refs: [3008, 1964, 1343, 627]
---

- **Date:** 2026-12-02 | **Status:** Accepted | **Pages:** [identity and access](/architecture/identity-access/#the-three-way-status-split)
- **Decision:** (#3008) `ComponentNameTaken`, `SystemNameTaken` and `LocationNameTaken` resolve the
  reference that selects the bucket through `resolvePlacementRef`: the parent within the tier's own
  `<resource>:read`, the location within `location:read`. Unreadable and nonexistent are one answer,
  byte for byte: 404 for a parent, the placement bind's 422 for a location, as a reference to nothing
  already answered. An ambiguous name is judged within read, so its candidates are rows the caller can
  read and are named. Whether the name is free stays a question about the whole bucket: a sibling the
  caller cannot read still takes it, because the unique constraint the advisory predicts does.
- **Context:** #627 made the advisories scope-blind on purpose, so availability matched the bucket
  asked about rather than the caller's grant, and the reference rode along with the bucket. That left
  the advisory as the probe ADR-1343 and ADR-1964 closed on the creates, drafts and moves: any holder
  of `<resource>:update` learned whether a parent outside its read existed (200 against 404), and by
  asking about child names, which names sat under it. The bucket and the reference are two questions;
  only the reference is a read.
- **Consequences:** A caller asking about a bucket under a parent it cannot read now gets a not-found
  where it got an answer. The console's create form only offers parents the caller can read, so it is
  unaffected. The root bucket names no reference and is unchanged.
