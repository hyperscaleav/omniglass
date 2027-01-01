---
title: Basics
description: "The model in one pass: the words Omniglass is built on, in the order the data travels: the fleet, collecting from it, evaluating it, acting on it, and seeing it."
sidebar:
  order: 1
---

Every monitoring system has the same shape: **collect, evaluate, raise, act, and see it the whole
time.** This page walks that shape once, naming each word as it appears. Each word is defined once in
the [glossary](/reference/glossary/); the sections that follow this one go deep on each.

## The fleet

The **fleet** is everything an install manages.

- A **component** is one managed piece of equipment or service: a display, a DSP, a cloud meeting service. Each
  is an instance of a **product**, a model a **vendor** sells, classified by its **component type**
  (display, projector, microphone).
- A **system** is the unit Omniglass monitors: a set of components in one location that works as one,
  with one health of its own. Its **system type** says what it is for (meeting, teaching, signage).
- A **standard** is the contract a system is built to. It declares the **system slots** the system
  fills (a main display, two table microphones) and how many working components each needs. That count
  is its **quorum**.
- A **location** is a place the fleet occupies, nested under the location it sits in, to any depth. Its **location type** says what kind of place it is and what it may sit under.

The products, vendors, types and drivers the fleet is typed by are the **catalog**: Omniglass ships
one, and an admin extends it.

## Collecting

An **outpost** is a collection process placed near the gear. (The server collects too, by default, any endpoint no outpost holds.) It reaches each component through an
**endpoint**, a connection over one **transport** (ssh, https, snmp, telnet), and runs **tasks** on
it: a poll on a cadence, or a listener it holds open. The product's **driver** is the recipe: what to
fetch, how to read the answer, and what can be set. The outpost parses at the edge and sends back
typed values, never raw device output.

What comes back is typed by the catalog: a **metric type** is a numeric series (a temperature, a
response time), a **property type** a categorical value (a power state, an input, a firmware
version), and an **event type** a discrete occurrence (a button press, a reboot). The same driver
work makes two vendors' displays report the same metric under the same name.

Not every value is collected. A **calc rule** derives a new value from others, such as a system's
count of components powered on. A **declared value** is what a component or system *should* hold
(this display's input is HDMI 1); Omniglass compares it with what the device reports and shows the
drift.

## Evaluating

An **event rule** watches signals and fires when its criteria hold: a display unreachable for two
minutes, a temperature over its line. A rule that carries a **severity level** raises an **alarm**
on the component, which stays raised until the criteria clear. A **system event rule** does the same
for a whole system: it reads the system's components and slots together (no picture on the input the
system expects, the average of a slot's temperature sensors) and the system's own values, and raises its
alarm on the system.

Health then rolls up. The shipped system rules pass the alarms of components and services up to the system. A fault matters
to a system when its slot has fewer working components than its quorum, so a spare covers a fault. A
system's health is its worst open alarm, and a location's the worst of everything in it. A system's health
is one of three values:

- **healthy**: nothing in it is down or degraded where it is needed;
- **degraded**: it still works, but has lost something it should have;
- **outage**: it cannot do its job.

A slot with fewer components than its quorum raises a Warning, which shows but changes no health.

Every change of health is recorded, so a system's health has a history.

## Acting

An **action rule** decides when a **notification** about an alarm is sent and to which
**notification targets**: a webhook, a mailbox, a user group or a person. A **command** is an
instruction sent to a component (power on, select an input), typed by a **command type**, with its
outcome recorded.

An alarm storm behind one dead switch pages once already: when what is behind the switch stops answering,
those alarms are grouped under the switch's, as caused alarms. Whoever can open the switch is paged for
it alone.

## Seeing it

Everything above is visible the whole time, in the console, the API and the CLI, which read the same
data. A **variable** is a named value set at one level of the fleet and inherited below it, and a
**secret** is an encrypted credential inherited the same way, so a password set at a building reaches
every component in it. A **tag** is an operator's key and value on anything in the fleet.

Who may see and do what is two layers: a **role** grants permissions to a **user** or a **user
group**, and the grant is scoped to part of the fleet. Every privileged action writes an **audit
event**.

## Limits today

- **Explore does not draw systems inside systems.** A system can have a parent system, and you set it in the console when you add or move a system. The parent's page lists a child system only when the child fills one of its slots or was added to it with no slot, and Explore lists every system under its location, never under its parent. Tracked in [#879](https://github.com/hyperscaleav/omniglass/issues/879).
- **No remediation flow or rollup.** An alarm does not run a flow (remediate, wait, check again, escalate), and alarms sharing an owner or a tag are not rolled up by location into one dispatch. Tracked in [#1344](https://github.com/hyperscaleav/omniglass/issues/1344) and [#1345](https://github.com/hyperscaleav/omniglass/issues/1345).

Next: [your first ten minutes](/getting-started/first-ten-minutes/), on a lab with a simulated fleet.
