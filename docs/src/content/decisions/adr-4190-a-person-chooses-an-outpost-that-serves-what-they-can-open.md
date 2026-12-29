---
title: "A person chooses an outpost that already serves a location or component they can open"
date: 2026-12-28
status: "Accepted"
summary: "Every write that names an outpost takes one check. Someone who reads outposts fleet-wide may name any. Anyone else may name one that already serves a location or component they can read. Any other name answers as an outpost that does not exist"
refs: [4190, 3514, 2687]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#which-outposts-you-may-choose), [outposts](/concepts/collection/outposts/#where-an-endpoint-is-collected)
- **Context:** an endpoint can be pinned to an outpost, and a location, a component or the platform can be bound
  to one ([ADR-3514](/developer/architecture/decisions/adr-3514/)). Several writes take an outpost by name, and a
  scope says which locations and components a person reaches. This says how a scope bounds the outposts a
  person may name.
- **Decision:** (#4190, the architect's ruling) a person may choose an outpost that already serves a place they
  can open. Someone whose `outpost:read` is fleet-wide may choose any.
  1. **What serves a place is what placement says today.** An outpost serves a location or a component when the
     cascade resolves that place to it: its own binding, the nearest above it, or the platform's. It serves a
     component with an endpoint pinned to it too. A binding a nearer one covers does not count.
  2. **The place is one the person can read,** by their own `location:read` or `component:read`.
  3. **Any other name answers as one that does not exist,** a 422, "outpost not found".
  4. **The choice never counts for itself.** The check runs before the write stores anything.
  5. **What is not a choice is not checked:** saving the outpost a row already has, taking a pin or a binding
     off, and choosing the server.
  6. **It is one check, in the Storage Gateway,** that every write naming an outpost calls. A test reads the
     routes that take an outpost out of the spec and fails on a new one that is not on its list.
  7. **A driver preview and the simulation routes keep what they ask for,** an `outpost:read` over the whole
     fleet, which is more than this rule asks.
- **What follows:** a new place that no outpost serves gets its first one from someone with a role over the whole
  fleet. After that, the people with a role there can choose it.
- **Rejected:** asking for a fleet-wide `outpost:read` on every write: someone who sets up one location could no
  longer pin to the outpost that already collects there. Giving an outpost a scope of its own to grant on: it adds
  a thing to keep in step with the bindings, which already say where an outpost works. A 403 for a name the person
  may not choose: a name outside your scope reads as not found everywhere else too.
