---
title: "Every key has one writer class, held at the Storage Gateway"
date: 2026-10-24
status: "Accepted, amended (#1582, #1625, #4196)"
summary: "Every metric, property and event type has exactly one **writer class** (`node-probe`, `platform`, `calc`, `collected`), resolved from code and the catalogs, never stored, and the Storage Gateway refuses any sample or event write whose writer the class does not admit: an invariant beside scope injection, not a per-route check. The reserved system family (`node-probe`, `platform`) is declared in code and closed to operator-created types by name; a node-probe key reads only as the node's observed series, its time capped at the database's clock, and health only as the rollup's; fusion reconciles sources within the `collected` class; no reserved prefix (#1094 decides one for its platform keys). **Amended (#1582):** the writer is per task group inside one batch. **Amended (#1625):** the platform keys take no prefix either; a platform key is reserved by its declaration in the code map, and a node lands its own platform keys on its platform component"
---

- **Date:** 2026-10-24 | **Status:** Accepted | **Pages:** [storage](/developer/architecture/storage/), [identity and access](/concepts/access/identity-access/), [metrics and properties](/concepts/telemetry/properties/), [collection](/concepts/collection/), [calculations](/concepts/rules/calculations/), [api](/developer/architecture/api/), [glossary](/reference/glossary/)
- **Decision:** The architect's ruling of 2026-10-24 (#1084, #1085, #1086): there is no path by which
  anything but the node writes what the console reads as the node's observation, and the rule is
  structural rather than a check each route remembers.
  1. **One writer class per key.** Every metric, property and event type has exactly one writer
     class, resolved from its name and the catalogs and never stored (`internal/writerclass`; read
     beside the type as `writer_class`): `node-probe`, the keys a node's own probes and session
     machine write, declared in `internal/collection/probekeys` (`collection-failed` among them
     now); `platform`, the keys only the Omniglass process itself writes (`health`, the rollup's
     verdict); `calc`, a key a calc rule names as its output; and `collected`, every other key.
     `node-probe` and `platform` are the **reserved system family**: fixed, internal, declared in
     code. The self-monitoring follow-on (#1094, the server, nodes, the bus, the database and the
     workers as components with built-in metrics only the binary writes) is the planned consumer of
     `platform`, which takes its keys without restructuring. **Amended (#1100):** a third reserved
     class, `command-lifecycle` (`command-issued`, a command's alone), joins the family, and what
     was stored before this ruling is held to it
     ([ADR-1100](/developer/architecture/decisions/adr-1100/)). **Amended (#4196):** a fourth
     reserved class, `alarm-lifecycle` (`alarm-raised` and `alarm-cleared`), joins too. Only a
     person raising or clearing an alarm writes it
     ([ADR-4196](/developer/architecture/decisions/adr-4196/)).
  2. **Each class admits a fixed set of writers**, the entry point a write comes through, each
     fixing the provenance it writes. `node-probe` admits the node lane alone, bound to the
     endpoint whose task the node ran; `platform` the process alone; `calc` the rule that outputs
     it, and an operator's declared value (which resolves ahead of the calculated one, by design);
     `collected` every observer (a driver's emits on the node lane, a push, a command's reply), a
     command's intended value, an operator's declared value and an event rule's event. The one
     declared row the reserved family admits is a key pin (the ssh host key, ADR-0157, and the tls
     certificate's public key, ADR-0160), set only through an endpoint's audited `:retry`. Operator and command are writers, not classes: a
     declared or intended row is never an observation, so it contests no observer.
  3. **Held at the Storage Gateway, as scope is.** Every gateway function that writes a sample or
     an event row names its writer and holds every row to its key's class before anything lands;
     a refusal is `ErrKeyWriterRefused`, a 422 naming the key and who writes it. A source guard
     fails on any function that writes a sample or event row without being a registered write path
     that runs the check, a table drives every registered path with a writer its key does not
     admit, and a migration that writes sample rows must be ruled as well. The declaration points
     refuse first with the same ruling: a command type's target, a driver spec's emits (and the
     node's interpreter, for a task derived before the refusal existed), a calc rule's output, an
     event rule's fire and clear types, and an operator-created type's name on every lane.
  4. **A node-probe key reads only as the node's observation.** The reads the reachability panel,
     the session pill and the ingest's transition guard compose over serve the observed series
     only, so no other provenance beside it stands in for the node's.
  5. **Fusion fits inside one class.** Same-key, multi-source reconcile is between the
     perspectives of the `collected` class (a driver's emits and a push, told apart by `source`):
     a writer class is the trust boundary, a source the sensor path within it. A reserved key has
     one observer and never fuses.
  6. **No reserved namespace.** Existing keys keep their names. The reserved family's exact names
     are closed to operator-created types on every lane, which the class resolution needs and a
     prefix would only repeat. A prefix buys one thing the invariant does not: names an operator
     cannot already hold when a later release ships a new reserved key. Today such a collision is
     not clean: the seed's authoritative upsert takes the operator's type over, so its later writes
     are refused naming the new writer, but the rows it wrote before read as the reserved key's.
     #1094's platform metrics are the likely case, so it decides the prefix (or a seed that refuses
     the collision) before it ships one.
  7. **A node's clock cannot outlive its tenure.** A node-probe sample dated more than five minutes
     past the database's clock is stored at the database's now, so a node cannot hold its account
     of an endpoint (or the gate and pin the worklist reads back) current after it stops holding
     the endpoint. Health reads serve the rollup's calculated rows alone, the platform's version
     of point 4.
- **Context:** The push lane's refusal of native keys (#1080) was one route's check on one surface.
  The other surfaces that land a sample (a declared value, a command, a driver's emits, a calc
  rule's output, the node lane itself) each answered who may write a key for themselves, or not at
  all, and `collection-failed`, declared outside probekeys, stayed outside the ruling (#1086). The
  calc rule's ownership of its output was the one structural precedent (a calc rule may not write a
  key a collection writes), with its ingest-side half left open. Generalizing that one primitive to
  every key, and holding it where every write already passes, closes the class rather than its
  instances. The split follows the code: a driver's emits and a push are one class because the
  shipped drivers emit `video-input` while a push may write it too, a command targets it, and the
  properties page's fusion exists to reconcile exactly that.
- **Amended (#1582): the writer is per group, inside one batch.** A node now lands one batch per tick
  carrying a group per task ([ADR-0311](/developer/architecture/decisions/adr-0311/)),
  so the writer the gateway holds a row to is no longer one per batch. Each group is bound to its own
  writer: the component and the endpoint of the task that produced it (point 2, "bound to the endpoint
  whose task the node ran"), with the node shared by every group of the batch. The gateway admits each
  group against its own writer before anything lands, and a group whose writer its keys' classes refuse
  is dropped alone with the rest of the batch landing. Provenance stays per row (`collector_node_id` and
  `source_conduit_id`), so own and fanned groups in one batch keep theirs. The class a key resolves to,
  and which writers a class admits, are unchanged. (#3633 renamed `source_conduit_id` to `upstream_component_id`.)
- **Amended (#1625): the platform keys take no prefix.** Point 6 left the prefix to #1094's platform
  metrics. They ship without one (#1094's ruling): a platform key is reserved by its declaration in the
  `platform` map in `internal/writerclass`, as `health` is, and closed to an operator-created type by
  that name. The collision point 6 names needs an operator type that already holds a name a release
  later declares; under the pre-deployment stance no operator data exists to hold one, so the seed's
  authoritative upsert stays the rule, and a release after the first external deployment that declares
  a new platform key decides then whether its seed refuses the collision. The platform class gains a
  second writer path beside the process's own: a node's self-report, admitted only for the declared
  node-self keys and only on the node's own platform component
  ([ADR-1625](/developer/architecture/decisions/adr-1625/)).
  A platform key in any task group, push, command or calc is refused as before.
