---
title: Basics
description: "The words Omniglass is built on, in the order data travels: the fleet, collecting, judging, acting and seeing."
sidebar:
  order: 1
---

These are the words Omniglass is built on, in the order data travels. The [glossary](/reference/glossary/) defines each one.

## The fleet

- A **component** is one managed device, app or service. It is an instance of a **product**, which has a component type and may name a vendor and a driver.
- A **system** is a set of components in one place that works as one, with one health of its own. It may carry a system type (what it is for) and a **standard** (the contract it is built to).
- A standard declares **slots**. Each slot has a quorum and an impact: outage, degraded or none.
- A **location** nests under another location to any depth. Its location type says what kind of place it is and what it may sit under.
- The **catalog** (vendors, products, types, drivers) ships seeded. An admin adds rows beside it.

More in [Locations, systems and components](/concepts/fleet/core-entities/).

## Collecting

An **outpost** reaches a component through an endpoint over a transport, running tasks that poll or listen. The **driver** is the recipe: what to fetch, how to parse it, what can be set. Parsing happens at the edge. Each value is typed by a metric type (numeric), a property type (categorical) or an event type (discrete). See [collection](/concepts/collection/) and [metrics and properties](/concepts/telemetry/properties/).

## Judging

- A **calc rule** derives a value from others. A **declared value** is what a component should hold, compared with what it reports.
- An **event rule** fires when its criteria hold. One with a severity level raises an **alarm** on the component until the criteria clear.
- **Health** is healthy, incomplete, degraded or outage. Incomplete means a required slot was never filled, which is commissioning, not a fault.
- A system takes the worst of its slots; a location takes the worst of what is in it. Every change is recorded, so health has a history.

See [health](/concepts/health-and-alarms/health/).

## Acting

- An **action rule** decides when a notification about an alarm goes to which **notification targets**: a webhook, an email, a user group, a user or a role.
- Alarms caused by an upstream outage are grouped under the root alarm and never page on their own.
- A **command** is an instruction to a component, typed by a command type, with its outcome recorded.

See [alarms and actions](/concepts/health-and-alarms/alarms-actions/).

## Around it all

A **variable** or **secret** is set at one level and inherited below it; a **tag** is a key and value on anything ([variables and secrets](/concepts/values/variables/)). A **role** grants permissions to a user or group, scoped to part of the fleet, and privileged actions write an audit event ([identity and access](/concepts/access/identity-access/)).

## Limits today

- A system's nesting is structural only: a parent is not a group of its subsystems, and the console has no surface for it. [#879](https://github.com/hyperscaleav/omniglass/issues/879)
- Event rules judge components only, not a system's own values, so a calc rule result cannot raise an alarm. [#1002](https://github.com/hyperscaleav/omniglass/issues/1002)
- No remediation flow, and no rollup of alarms by owner or tag into one dispatch. [#1344](https://github.com/hyperscaleav/omniglass/issues/1344), [#1345](https://github.com/hyperscaleav/omniglass/issues/1345)
