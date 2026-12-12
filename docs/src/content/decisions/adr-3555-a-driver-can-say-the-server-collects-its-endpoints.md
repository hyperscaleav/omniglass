---
title: "A driver can say the server collects its endpoints"
date: 2026-12-11
status: Accepted
summary: "A driver spec may declare collector: server. Its endpoints are then collected by the server, below the endpoint's own pin and above every binding. The placement source is driver, and a change of the declaration is a placement move that takes the placement lock and the secret guard"
refs: [3555, 3514, 3553, 3511]
---

- **Date:** 2026-12-11 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [cascade](/concepts/values/cascade/), [driver spec](/developer/integration/driver-spec/)
- **Decision:** A driver spec has one new field, `collector`: `outpost` (the default, follow the outpost
  settings) or `server`. The order of
  [ADR-3514](/developer/architecture/decisions/adr-3514/) gains a step: the endpoint's own pin, then the
  driver's declaration, then the nearest component binding, the nearest location binding, the platform
  binding, and the server. The placement read names it with the new source `driver`, and `source_name`
  is the driver. It is for the rare driver with one endpoint only the server can reach. Three
  rulings shape it:
  - **Spec level, per driver.** A driver is attached to an endpoint one to one, so the spec's own
    field is the endpoint-level declaration. It covers every endpoint attached through that driver. A
    component's other endpoints, on other drivers, still follow the bindings.
  - **The resolver reads it.** `endpoint_placement_for` reads a generated column, `driver.collector`
    (the spec's `collector`), through a partial index. The fast paths of
    [ADR-3553](/developer/architecture/decisions/adr-3553/) stay: with no driver that declares the
    server, the function runs the same statements as before and costs the same. With one, it takes the
    general path, which checks each endpoint's driver and leaves a declaring endpoint out of the
    component walk. Routing, worklists, task owners, sim address claims and the secret guard all read
    the resolver, so they agree with no change of their own, except that an endpoint attach or edit
    that has no read yet asks the driver directly (`bindingCollector`).
  - **A change of the declaration is a placement move.** A driver edit that sets a spec takes the
    `placement/write` lock before any row lock, reads the collectors of the driver's endpoints before
    and after, and runs the same secret guard, sim address claim and worklist announcement as a binding
    write. Without `secret:bind` on a moved secret, the whole edit is refused (403) and nothing
    changes. A boot write that keeps the collector, which is nearly every boot, takes no lock and reads no placement. It checks again once it holds the driver row, since another server may have changed the collector meanwhile, and starts over with the lock if its write would change it. The boot seed's write of a shipped driver whose collector changed still moves the endpoints, since
    no caller exists to hold the right, and writes one audit row (verb `move`, resource `driver`, no
    actor) in the same transaction. The row names the driver, how many endpoints moved, and from which
    collector to which. The server already holds every secret, and taking a release is the operator's
    choice, so the move is logged and not refused.
- **Context:** A device driver sometimes has one endpoint that talks to a service only the server can
  reach. The only tool was a pin on each such endpoint, set by hand on every site. The driver knows
  this once, for every site. It is not the cloud API pattern: a cloud API gets its own standalone driver
  on one cloud component, and how its data links to devices is [#3556](https://github.com/hyperscaleav/omniglass/issues/3556).
  The field is a driver fact and not a binding, so it cannot be shadowed by a component or location
  binding, which is the point; a pin still can, because an operator who pins on purpose knows more than
  the driver. A stored `placement.source` column was not added: nothing is stored, as in ADR-3514.
