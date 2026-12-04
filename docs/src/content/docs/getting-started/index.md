---
title: Overview
description: "Omniglass is open source monitoring and control for AV and IT fleets, built to see whole systems rather than single devices."
sidebar:
  order: 0
---

Omniglass monitors and controls AV and IT fleets: the meeting rooms, displays, codecs, microphones, switches and services an organization runs. It is open source and self-hosted: one server over a PostgreSQL database you run, with a web console, an API and a CLI over the same data.

## Why AV needs its own tool

Most monitoring tools were built for servers. AV fleets differ in three ways:

- **You usually cannot install software on the device.** Most AV gear is a firmware appliance. Omniglass reaches each device from the outside, from an [outpost](/concepts/collection/outposts/) on your network, over whatever the device offers: SNMP, a web API, SSH, Telnet, or raw TCP or UDP.
- **There is no common interface.** Each vendor, and often each product, has its own protocol and its own names for the same reading. A driver for each product turns its readings into common signals, so a display from one vendor reads like a display from another.
- **What matters is the system, not the device.** A meeting room works only when its display, codec, microphones and control panel work together, and you run many rooms. Omniglass groups devices into systems and shows the health of each system and each location.

A system's design says which devices it needs. Losing a required device is an outage. Losing a redundant one, such as a backup microphone, leaves the system degraded but working:

```d2
direction: up
classes: { node: { style.border-radius: 8 }; warn: { style: { border-radius: 8; bold: true } }; down: { style: { border-radius: 8; bold: true } } }
c1: "Display: up" { class: node }
c2: "Video bar: up" { class: node }
c3: "Backup mic: down\n(redundant)" { class: down }
system: "Boardroom system\ndegraded" { class: warn }
floor: "Floor 3\ndegraded" { class: warn }
c1 -> system
c2 -> system
c3 -> system
system -> floor
```

Learn the terms in [Basics](/getting-started/the-model/), or bring up a working lab in the [Quick start](/getting-started/first-ten-minutes/).
