---
title: Overview
description: "Omniglass is open, self-hosted observability and control for AV and IT fleets, built around systems rather than hosts."
sidebar:
  order: 0
---

Omniglass is open source, self-hosted observability and control for AV and IT fleets: one Go server over a PostgreSQL database you run. The console, API and CLI share the same data.

IT monitoring assumes an agent, a standard API, and a host as the unit of interest. AV has none of these:

- **No agent.** An [outpost](/concepts/collection/outposts/) near the gear asks each device from outside.
- **No standard API.** A driver turns each product's reading into one common signal.
- **Systems, not hosts.** Components make up systems; systems sit in nested locations. Health and alarms attach where you work.

A required component down is an outage; a redundant one only degrades the system ([health](/concepts/health-and-alarms/health/)):

```d2
direction: up
classes: { node: { style.border-radius: 8 }; warn: { style: { border-radius: 8; bold: true } } }
c1: "Display: up" { class: node }
c2: "Video bar: up" { class: node }
c3: "Backup mic: down\n(redundant)" { class: node }
system: "Boardroom system\ndegraded" { class: warn }
floor: "Floor 3\ndegraded" { class: node }
c1 -> system
c2 -> system
c3 -> system
system -> floor
```

Learn the words in [Basics](/getting-started/the-model/), or try a lab in the [Quick start](/getting-started/first-ten-minutes/).

## Limits today

- An alarm notifies but runs no remediation flow (remediate, wait, check, escalate). [#1344](https://github.com/hyperscaleav/omniglass/issues/1344)
