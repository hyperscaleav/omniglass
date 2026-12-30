---
title: "An endpoint keeps the exact secret picked for it"
date: 2026-12-30
status: "Accepted"
summary: "An endpoint stores the id of the secret picked for it, and the secret is one that applies to its component. A name picks the nearest one at the attach. The server sends that secret by its id, and only while it still applies"
refs: [820]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [collection](/concepts/collection/), [outposts](/concepts/collection/outposts/), [storage](/developer/architecture/storage/), [secrets](/admin-guide/values/secrets/)
- **Context:** a secret's name is unique only on its owner, so a component, its location and the platform can each
  have a secret of the same name. An endpoint needs one of them, and needs it to stay the same one.
- **Decision:** the endpoint keeps the exact secret you picked, and it is one that applies to its component.
  1. **Picked once, at the write.** The choices are the secrets that apply to the component: its own, its parents',
     its location's, the platform's. A name takes the nearest, an id takes that one. The read, bind and admin-tier
     checks run on that secret alone. If the caller may not use it, the write is refused as it is for a secret that
     does not exist, and no other secret is tried.
  2. **Stored and sent by id.** `endpoint.inputs` holds the secret's uuid, or `env:<name>` for a secret the server's
     environment declares, which has no row. A new secret of the same name changes nothing.
  3. **Sent only while it applies.** A component can move, so each delivery checks that the secret still applies to it.
     When it does not, nothing is sent, and the endpoint says so. It is sent again if the component moves back.
  4. **Shown by name.** Reads show the secret's current name and its state: ready, deleted, does not apply, or pick
     again. Sending the shown name back keeps the secret held.
  5. **One rule for every write.** An attach, an edit, a plan, a system made with its components, and a change of
     collector all judge the same secret. A driver preview has no component, so it takes an id, or a name when the
     caller can use only one secret of that name.
- **Rejected:** a foreign key from a join table: a second place to keep in step with `inputs`, and an environment
  secret has no row to point at. Refusing a move that takes a component out of its secret's reach: a move is about
  where the device is, and the endpoint says what to fix. Turning stored names into ids at the upgrade: only a
  person can say which secret was meant.
- **Breaking:** an endpoint that holds a name is sent no secret and reads "pick again". Attach it again, or edit it
  and pick its secret.
