---
title: "A simulated PoE switch answers its ports, its LLDP neighbors and its forwarding table"
date: 2026-11-28
refs: [1252, 1648]
---

The Gantry PoE 8 is a new simulated family of one: a managed eight-port Power over Ethernet switch, read over
SNMP. It serves the system group, IF-MIB's ifTable and ifHighSpeed (link, speed, error counters), RFC 3621's
detection status and main supply watts, and a Gantry enterprise arc for the chassis (cpu, temperature, fan, PoE
milliwatts and budget used) and the per-port PoE draw and error total. Its driver, `gantry-poe-snmp`, reads
identity and the chassis' health; the ports are served, not yet collected.

The ports are wired by a fixed rule, so a room's rack is the same every time: the bar on port 1, the camera on 2,
the codec on 3, the touch panel on 4, the scheduling panel on 5, the people counter on 6, the control processor
on 7, and port 8 the uplink. A port's peer is the component of that product in the switch's own room, named by an
identity token in the port's defaults. A room without it leaves the port empty, and an empty port is down at no
speed and no power.

What a real switch knows of its neighbors is served too, so a later dependency discovery (#1648) has real data to
read: LLDP-MIB's `lldpRemTable` (the peer's chassis MAC, port and system name, which is its hostname, per port) and
Q-BRIDGE-MIB's `dot1qTpFdbTable` (each peer's MAC and the port it was learned on). No poll reads either table yet,
and nothing here wires or discovers a dependency.

To give the switch a peer's address, the room-peer token has a second form: `{room-component:mac:<product>}` is the
MAC the peer reports of itself, the same function of its id the peer's own state uses. The divisible conference
standard gains a `network-switch` slot, filled in the corporate lab scenario's auditorium and in both dev-fleet
boardrooms.
