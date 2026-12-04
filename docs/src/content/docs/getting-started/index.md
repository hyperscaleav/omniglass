---
title: Overview
description: "Omniglass helps operators monitor and manage integrated systems as a whole, not just the devices in them."
sidebar:
  order: 0
---

Omniglass helps operators monitor and manage integrated systems: AV, security, fire, or anything else built from many devices and services working together.

The people who use a system care about the system, not the devices in it. A professor teaching a class does not care that the switcher, the DSP and the control system are all fine if the projector lamp has gone out: for them, the system is broken. The opposite happens too. A backup device can fail and nobody using the system notices. Omniglass watches every device and service, and tells you what each failure means for the system and the people using it.

It is open source and self-hosted: one server over a PostgreSQL database you run, with a web console, an API and a CLI over the same data.

## Why integrated systems need their own tool

Most monitoring tools were built for servers. Integrated systems differ in three ways:

- **You usually cannot install software on the device.** Most devices are firmware appliances. Omniglass reaches each device from the outside, from an [outpost](/concepts/collection/outposts/) on your network, over whatever the device offers: SNMP, a web API, SSH, Telnet, or raw TCP or UDP.
- **There is no common interface.** Each vendor, and often each product, has its own protocol and its own names for the same reading. A driver for each product turns its readings into common signals, so a display from one vendor reads like a display from another.
- **What matters is the system, and you have many.** Omniglass groups devices into systems, such as an auditorium's AV system, a building's PA system or a hospital's nurse call system, and shows the health of each system and of each location they are in.

A system's design says what losing each device means. Losing the main display is an outage. Losing a backup microphone the design marks as less critical leaves the system degraded: the people using it notice nothing, but you can see it needs attention:

```d2
direction: up
classes: { node: { style.border-radius: 8 }; warn: { style: { border-radius: 8; bold: true } }; down: { style: { border-radius: 8; bold: true } } }
c1: "Display: up" { class: node }
c2: "Video bar: up" { class: node }
c3: "Backup mic: down\n(less critical)" { class: down }
system: "Conference room AV system\ndegraded" { class: warn }
floor: "Floor 3\ndegraded" { class: warn }
c1 -> system
c2 -> system
c3 -> system
system -> floor
```

The rest of these docs build on a handful of terms: component, system, standard, location and a few more. [Basics](/getting-started/the-model/) explains each one in a line or two and shows how they fit together. If you would rather see Omniglass working first, the [Quick start](/getting-started/first-ten-minutes/) brings up a lab with a simulated fleet on your own machine, where you can break a device and watch what happens.
