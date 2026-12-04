# Primitive first

Build the **reusable primitive first, then consume it.** A behavior that more than one feature
needs is a primitive: define it once, test it once, and write every consumer against it. Do not
inline a one-off where a primitive belongs, and do not grow a second variant of something that
already exists.

## Why

- **One tested thing, not N.** A primitive carries its own full test set, so every consumer
  inherits correctness. N inlined copies are N places to drift and N places a bug can hide.
- **Consistency by construction.** When one engine backs every site, a contributor (and an
  operator) learns it once: the `filter` you write for a dynamic group is the `filter` you write
  for a list.
- **The learning tool renders the real engine.** Operator surfaces teach a concept by running the
  primitive against real data ([learning tool](learning-tool.md)), so a primitive is
  the teaching artifact, not a diagram.

## The primitives the system is written against

| Primitive | One model for | Doc |
|---|---|---|
| **Expression engine** | list `filter`, rule `scope`, dynamic-group membership, `fire_criteria`, calc `reduce` | [expressions](https://docs.omniglass.hyperscaleav.com/concepts/rules/expressions/) |
| **view binding** | reads no typed route was written for (typed series or rows per primitive, `POST /views:run`) | [views](https://docs.omniglass.hyperscaleav.com/developer/architecture/views/), [UI](https://docs.omniglass.hyperscaleav.com/developer/architecture/ui/) |
| **Storage Gateway** | the only DB door: scope and in-transaction audit by construction | [storage](https://docs.omniglass.hyperscaleav.com/developer/architecture/storage/), [identity and access](https://docs.omniglass.hyperscaleav.com/concepts/access/identity-access/) |
| **Cascade** | resolving config, credentials, and variables down one tree | [cascade](https://docs.omniglass.hyperscaleav.com/concepts/values/cascade/) |
| **Admission consumer and the two lanes** | the one owner fence and the one data / record split on the bus | [messaging](https://docs.omniglass.hyperscaleav.com/developer/architecture/messaging/) |
| **Timer and clock** | schedule, watchdog, for-duration, and runbook-wait, all one durable model | [time](https://docs.omniglass.hyperscaleav.com/developer/architecture/time/) |
| **The `action` row** | every long-running operation's handle, rule-fired or API-called | [API](https://docs.omniglass.hyperscaleav.com/developer/architecture/api/), [alarms and actions](https://docs.omniglass.hyperscaleav.com/concepts/health-and-alarms/alarms-actions/) |
| **`property_type` catalog** | one catalog across metric, state, and log | [properties](https://docs.omniglass.hyperscaleav.com/concepts/telemetry/properties/) |

## How to apply

- **Reach for the primitive before writing the one-off.** Need a filter, a read, a scheduled fire,
  a scoped query? It already exists, consume it. If you are about to hand-roll one, stop.
- **Extract on the second use, not the third.** The moment a pattern is copied it is a primitive
  that has not been named yet. Pull it out, give it tests, point both callers at it.
- **A primitive lands with its tests and its first consumer in the same slice** (vertical, not
  horizontal): build the primitive, prove it with one real consumer, ship both. Procedural
  skills make this doctrine repeatable, ported as their subsystems land: `/add-inventory-view`
  exists today; a collection-primitive skill and a canonical-property skill follow with the
  collection-engine and catalog slices.
- **Do not fork an engine.** A second filter language, a second DB path, a second timer model is
  the anti-pattern this doctrine exists to prevent.

This composes with the others: the [API](api-first.md) is generated from the
primitives, [test-driven](test-driven.md) tests each primitive once, and the
[learning tool](learning-tool.md) renders the real one.
