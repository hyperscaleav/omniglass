---
title: Basics
description: "The handful of terms Omniglass is built on, what each one is for, and how they fit together."
sidebar:
  order: 1
---

Omniglass uses a small set of terms throughout the console and these docs. This page walks through them in the order data moves: from the devices you manage, to the readings collected from them, to the alarms and notifications those readings can trigger. If you forget what a term means later, the [glossary](/reference/glossary/) has a short definition of each.

## Your fleet

- A **component** is one thing you manage: a display, a codec, a DSP, a switch, an app or a cloud service.
- A **system** is a group of components that does one job together, such as a lecture hall's AV system, a building's PA system, a hospital's nurse call system or a building's security system. Health is reported for the whole system, because that is what your users feel.
- A **standard** is a repeatable design for a kind of system: for example, every small conference room's AV system has one display, one video bar and two microphones. It lists a **slot** for each part, how many components each slot needs, and what happens to the system's health if a slot falls short.
- A **location** is where systems and components live, in a tree as deep as you need. You define the kinds of location you use, such as region, site and building.

More in [Locations, systems and components](/concepts/fleet/core-entities/).

## The catalog

The catalog describes the kinds of things in your fleet: vendors, products, component types and system types, drivers, and the types of values you collect. Omniglass ships the common entries: component and system types, the types of values most devices report, and example products with drivers for the simulated lab. Admins add the vendors, products and drivers they actually run, and any types Omniglass does not ship. See [products and vendors](/admin-guide/catalog/products/).

## Data collection

- An **outpost** is a small Omniglass server that runs inside your network, near the devices. It reaches each component through whatever the device offers (an IP address and a protocol such as SNMP, HTTP or SSH), on a schedule, and sends what it reads back to the main server.
- A **driver** tells the outpost how to talk to one product: what to ask for, how to read the answer and which commands the product accepts. Each product in the catalog names its driver.
- Every reading becomes a typed value: a **metric** is a number over time (temperature, fan speed), a **property** is a current setting or state (firmware version, power state), and an **event** is something that happened (a call ended). Drivers can also collect raw **log** lines.

See [how collection works](/concepts/collection/).

## Health, rules and alarms

- An **event rule** watches values and fires when its conditions are met, such as a device that stops answering. A **calc rule** computes a new value from others, such as an average across a system.
- When an event rule with a severity fires, it raises an **alarm** on the component: a record that something is wrong, which stays open until the condition clears.
- A component's **health** comes from its open alarms: a High or Disaster alarm puts it in **outage**, a Warning or Average alarm makes it **degraded**, and an Info alarm has no effect.
- A system's health comes from its slots. A component in outage no longer counts toward its slot. When a slot has fewer working components than it needs, the system takes that slot's impact: outage or degraded. A slot that was never filled makes the system **incomplete**, which means it is not finished, not that it is broken.
- A location shows the worst health of the systems in it.

See [health](/concepts/health-and-alarms/health/).

## Actions

- An **action rule** decides what Omniglass does when an alarm is raised or cleared: send **notifications**, issue **commands**, or both.
- A **notification target** is where a notification goes: a webhook, an email address, a user, a user group or a role.
- When a device fails, alarms on the devices that depend on it are grouped under the first alarm and do not notify on their own, so one failure sends one message.
- A **command** is an instruction to a component, such as power on, change input or set volume. You can send one by hand, or an action rule can send it for you, for example to power-cycle a device that stops answering. Its result is recorded either way.

See [alarms and actions](/concepts/health-and-alarms/alarms-actions/).

## Shared values and access

- A **secret** holds a credential, such as an SNMP community or a device password. Set it once on a location and every component below uses it, unless one sets its own.
- A **variable** holds a shared setting the same way, set once and inherited down the tree.
- A **tag** labels anything with a key and value for something Omniglass does not track, such as a cost center. A tag on a location applies to everything below it.
- A **role** is a set of permissions you grant to a user or group, limited to part of the fleet if you like. Changes to the fleet and to who can do what are recorded in the audit trail.

See [variables and secrets](/concepts/values/variables/) and [identity and access](/concepts/access/identity-access/).

That is the whole model. To watch it work, the [Quick start](/getting-started/first-ten-minutes/) brings up a lab on your machine where you break a device and see the alarm open and the system's health change. When you want more depth on any of these terms, [Core Concepts](/concepts/) covers each one.
