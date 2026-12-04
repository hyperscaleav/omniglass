---
title: Overview
description: "Omniglass helps operators monitor and manage integrated systems as a whole, not just the devices in them."
sidebar:
  order: 0
---

Omniglass helps operators monitor and manage integrated systems: AV, security, fire, or anything else built from many devices and services working together. The people who rely on a system care whether it works, not whether one device in it answered. Omniglass watches every device and service, and tells you whether each system is working as a whole.

It is open source and self-hosted: one server over a PostgreSQL database you run, with a web console, an API and a CLI over the same data.

## Why integrated systems need their own tool

Most monitoring tools were built for servers. Integrated systems differ in three ways:

- **You usually cannot install software on the device.** Most devices are firmware appliances. Omniglass reaches each device from the outside, from an [outpost](/concepts/collection/outposts/) on your network, over whatever the device offers: SNMP, a web API, SSH, Telnet, or raw TCP or UDP.
- **There is no common interface.** Each vendor, and often each product, has its own protocol and its own names for the same reading. A driver for each product turns its readings into common signals, so a display from one vendor reads like a display from another.
- **What matters is the system, not the device.** An auditorium's sound system, a video conferencing system or a building's access control works only when its parts work together, and you run many systems. Omniglass groups devices into systems and shows the health of each system and each location.

A system's design says which devices it needs. Losing a required device is an outage. Losing a redundant one, such as a backup microphone, leaves the system degraded but working:

```d2
direction: up
classes: { node: { style.border-radius: 8 }; warn: { style: { border-radius: 8; bold: true } }; down: { style: { border-radius: 8; bold: true } } }
c1: "Display: up" { class: node }
c2: "Video bar: up" { class: node }
c3: "Backup mic: down\n(redundant)" { class: down }
system: "Video conferencing system\ndegraded" { class: warn }
floor: "Floor 3\ndegraded" { class: warn }
c1 -> system
c2 -> system
c3 -> system
system -> floor
```

Learn the terms in [Basics](/getting-started/the-model/), or bring up a working lab in the [Quick start](/getting-started/first-ten-minutes/).
