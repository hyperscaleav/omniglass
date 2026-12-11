---
title: "An outpost is set once for a location and worked out on every read"
date: 2026-12-11
status: Accepted
summary: "Placement is a cascaded value kept in its own typed table, outpost_binding, with no system owner. The collector of an endpoint is worked out from the bindings on every read by one resolver, and no effective outpost is stored"
refs: [3514, 3513]
---

- **Date:** 2026-12-11 | **Status:** Accepted | **Pages:** [cascade](/concepts/values/cascade/), [outposts](/concepts/collection/outposts/), [outposts and reachability](/user-guide/collection/outposts/)
- **Decision:** An operator sets an outpost once, for the platform, a location or a component, and every
  endpoint under it uses it. The order is the endpoint's own pin, then the nearest component binding,
  then the nearest location binding, then the platform binding, then the server. There is no system
  band: a system is a set of parts, and each part is collected where it is. Two rulings shape it:
  - **Worked out on every read.** No effective outpost is stored on the endpoint or the component.
    One SQL resolver, the views `component_placement` and `endpoint_placement`, gives the answer, and
    every routing query joins it: the worklist, command routing, on-demand runs, task owners and the
    change nudge. With nothing bound, every endpoint resolves exactly as before. On a fleet of 3,000
    endpoints the resolver costs about 5 ms to read in full.
  - **Its own typed table.** A binding is a row of `outpost_binding`, owned on the cascade's exclusive
    arc (platform, location or component), at most one per owner. Its value is a real key to an
    outpost, and an empty value means the server collects there. The API and CLI say it with a
    field of its own (`server_collects`, flag `--server-collects`), not a null outpost, the way an
    endpoint pins to the server with `pinned_to_server`; exactly one of `outpost` and `server_collects`
    is required. It is not called `server`, because the CLI's global `--server` is the server's address. Deleting an outpost deletes its
    bindings, so a name can never dangle, and the endpoints fall back to what resolves above.
- **Context:** An operator with a site of hundreds of endpoints had to set the outpost on each one, and
  a new endpoint under a bound location started on the server. A stored effective column would have been fast to
  read but would need a writer for every move of a component, a location or a binding, and a missed writer
  is a silent mis-route. Working it out on every read cannot drift, and the measured cost is small
  because each band walks down from the bindings, so with nothing bound it costs nothing. A
  free-form setting or a column on the location was rejected: a setting cannot be a real key to an
  outpost, so deleting the outpost would leave a dangling name, and a column on each owner kind would
  scatter one rule across three tables. A binding that names the server is kept as an explicit
  answer, not an absence, so a location can be carved out of a platform-wide outpost. An outpost delete
  cascades the binding rather than turning it into "the server", so a delete never moves endpoints
  onto the server by accident. The older ADR-3513 rule that a blank outpost means the server stands:
  a pin or binding with no outpost is the server, and an endpoint nothing locations is the server's too.
- **Credentials follow the collector (decided in review):** a write that changes the collector an
  endpoint resolves to hands that endpoint's attached secrets to a new place, so it takes `secret:bind`
  over each, as an endpoint edit already does. The moved set is the endpoints whose effective collector
  differs before and after the write, read inside its transaction, so a write that moves nothing carrying a
  secret asks nothing more, and a refusal changes nothing. This covers binding set and delete at every
  tier, moving a component or a location, clearing a pin, and deleting an outpost (decided to gate: its
  delete is admin-only, so the check costs the operator who holds `secret:bind` nothing, and it keeps a
  role with only `outpost:delete` from handing an inherited credential to the server). An endpoint edit
  now judges a change on the collector before and after, not on its own pin.
- **A pin can be cleared:** an empty `outpost` in an endpoint edit clears the outpost pin, as an empty
  label clears a label, and `pinned_to_server: false` clears the server pin.
- **One resolver per level:** `location_placement` gives a location its collector, `component_placement`
  builds on it, and `endpoint_placement` on that. The location read, the component read and every routing
  query read the same views.
