---
title: "Placement is still worked out on every read, and costs less"
date: 2026-12-11
status: Accepted
summary: "The placement functions skip work no binding needs, reuse their plans and are called on only the endpoints a statement names. No placement cache or generation counter was built, because the cost that is left is small at the cadence the fleet runs"
refs: [3553, 3514]
---

- **Date:** 2026-12-11 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [cascade](/concepts/values/cascade/)
- **Decision:** The collector of an endpoint is still worked out from the bindings on every read, by the
  same three functions as in [ADR-3514](/developer/architecture/decisions/adr-3514/). They are cheaper in five ways, and
  nothing is cached or stored:
  - **Skip what no binding needs.** With no place binding and no component binding, a function answers
    from the endpoint's pin and the platform binding alone and never calls the function under it. A
    walk up the places starts only when a place binding exists. A component with no parent has nothing
    to walk, so only components that have a parent start one.
  - **Walk at most 64 levels.** A walk up the places or up the components stops after 64 levels
    instead of tracking every path it has seen. The trees cannot hold a cycle (every parent change is
    checked), so this only matters for a tree more than 64 levels deep, where a binding above level 64
    would be missed. No real site comes close.
  - **Plan once.** The functions are plpgsql and use a generic plan, so a call does not plan its
    statements again. This was most of the fixed cost of a read of one endpoint.
  - **Resolve once per pull.** An outpost's worklist pull works out which endpoints it holds one time,
    then reads their tasks, their newest change time and their path upstreams by id. It used to run the
    resolver three times.
  - **Point reads, not the fleet view.** The component's endpoint list, the command read and delivery
    statements, the settle watches, the queue health redelivery count, the simulator reads, the
    closed-loop poll targets, a single task owner and the secret-user nudge now call the function on
    the endpoints they name. The views are left for reads that want every endpoint (the endpoint and
    task lists, and the placement writes under their lock).
- **What it costs now.** The same `BenchmarkPlacement` on 3,000 endpoints, 6 outposts and about 130
  bindings, before and after, with the statements as they read before bindings for comparison.

  | Statement | Before bindings | Nothing bound, was | Nothing bound, now | Bound, was | Bound, now |
  | --- | --- | --- | --- | --- | --- |
  | Task owners for a batch of 200 (ingest) | 0.55 ms | 2.7 ms | 0.73 ms | 3.4 ms | 1.7 ms |
  | One endpoint read | 0.07 ms | 1.7 ms | 0.42 ms | 2.0 ms | 0.81 ms |
  | One component's placement | none | 1.7 ms | 0.63 ms | 1.7 ms | 0.91 ms |
  | An outpost's worklist pull | 1.0 ms | 1.8 ms | 1.2 ms | 18.6 ms | 9.3 ms |
  | Every endpoint's placement | none | 3.4 ms | 0.82 ms | 6.4 ms | 4.7 ms |

  With nothing bound, ingest is within 0.2 ms of what it was before bindings. Bound, a batch of 200
  costs 1.7 ms. At a 30 second cadence a 3,000 endpoint fleet makes one such batch every two seconds,
  so ingest owner lookups use under 0.1 percent of one database core.
- **No cache.** [#3553](https://github.com/hyperscaleav/omniglass/issues/3553) proposed a placement
  generation: a counter row bumped by every placement write, and an in-process map of endpoint to
  collector tagged with it. It was not built. The cheap changes above brought ingest back near its old
  cost when nothing is bound, and the bound cost is small in absolute terms. A cache adds a second
  copy of the answer, and the ownership check on ingest would have to compare the counter in the same
  statement to never accept a batch from an outpost that just lost an endpoint. That risk is not worth
  1 ms. If a later measurement shows bound ingest or a bound pull is the limit, the generation is the
  next step, and the secret-bind guard and the simulator address claim still read the live functions
  inside their transaction, never a cache.
- **Context:** The functions were SQL functions with a recursive walk in each. Their cost was mostly
  fixed: planning three statements on every call and walking trees that held no binding. The bound
  pull stays the costliest read because a bound outpost's candidate set is every endpoint its bindings
  reach, about 900 here, and the resolver then keeps the 245 that are its own.
