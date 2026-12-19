---
title: "A device is linked to the cloud that feeds it by its identity binding"
date: 2026-12-11
status: Accepted
summary: "The identity binding is the one link between a cloud component and each device or room it feeds. A product names the clouds that feed it one to many, and creating a device links it, with its cloud ID allowed to wait, an overdue value reads missing for any source, and a cloud outage explains the alarms of the devices it feeds"
refs: [3556, 1282, 1396, 1395, 2608, 3562, 3563, 3564, 3565]
---

- **Date:** 2026-12-11 | **Status:** Accepted | **Pages:** [collection](/concepts/collection/)
- **Context:** A cloud API is collected once. One cloud driver runs on one cloud component, and the
  fan-out ([ADR-1282](/developer/architecture/decisions/adr-1282/)) sends each value to the device or room
  it names. One cloud can feed hundreds of devices, so polling it from each device would hit the
  vendor's rate limits. This record decides how a device is linked to the cloud that feeds it. It is
  separate from a device driver sending one of its own endpoints to the server
  ([#3555](https://github.com/hyperscaleav/omniglass/issues/3555)).
- **What is there today.** The link already exists, and it is explicit: an `identity_binding` row ties
  one cloud component, one match key and one value (for example `ucc-device-id` `R-415A-codec`) to one
  owner, a component or a system. Only that row routes a cloud's value; an identity with no row lands in
  the cloud component's inbox. What is missing is everything that reads the row:
  - A device's page never says what feeds it. Only the cloud component's page lists its bindings.
  - When a cloud stops naming a device, its last values stay live with no sign anything changed.
  - A device fed only by a cloud reads unknown health, since only its own endpoints count as observed.
  - When the cloud component goes down, alarm correlation cannot explain the alarms on the devices it
    feeds, because it only follows dependency edges.
  - Nothing says a product is normally fed by a cloud, so a device that should be linked and is not
    goes unnoticed.
- **Decision:**
  - **The binding is the link.** No second link row and no stored dependency edge. Devices and rooms
    are linked the same way.
  - **A product says where its data comes from** ([#3562](https://github.com/hyperscaleav/omniglass/issues/3562)).
    Explicit beats implicit. A product (or, for rooms, the system's standard) lists its own driver,
    which collects from the device one to one, and any cloud drivers that also feed it one to many,
    with the match key each cloud names it by. Creating a device of that product always asks which
    cloud component feeds it, and fills it in when the instance has only one cloud component of that
    driver. The link is made at create even when the device's ID in that cloud is not known yet: the
    binding's value may stay empty and reads "waiting for its ID" until discovery matches it or a person
    types it. "Not in this cloud" is a valid answer, because whether a device is enrolled is a site's
    choice; such a device shows "Not linked to" that cloud on its page, never an alarm. The product and
    device pages show both sources.
  - **Each link records when it was last named** ([#3563](https://github.com/hyperscaleav/omniglass/issues/3563)),
    and that counts as the device being observed. The device page lists what feeds it and when
    ([#1396](https://github.com/hyperscaleav/omniglass/issues/1396)).
  - **Missing data is one idea for every value** ([#3564](https://github.com/hyperscaleav/omniglass/issues/3564)).
    A value that is overdue against its poll interval reads missing, whether its device went silent or
    its cloud stopped naming it. Rules can test missing, and default rules ship turned off. A quiet feed
    raises no alarm unless a rule is turned on for it.
  - **A cloud outage explains its devices' alarms** ([#3565](https://github.com/hyperscaleav/omniglass/issues/3565)).
    Correlation and a device's Upstream list read each binding as a feed edge when they run. Nothing is
    stored, so it cannot drift from the bindings.
- **Rejected:**
  - A separate device-to-cloud row beside the binding: two writes and two permission checks for one
    link, and the two could disagree.
  - A stored `feed` kind of dependency edge: dependency edges join components only, while many bindings
    own a room, and every binding would be copied.
  - An alarm on every quiet feed by default: whether a device should be fed is a site's choice, so a
    default alarm would be wrong for many sites.
- **Amended (#3624):** the relationship is now the one link. Every `identity_binding` row became one
  (a manages relationship, or schedules for a booking service's room), for systems and components alike,
  and the binding table is gone
  ([ADR-3624](/developer/architecture/decisions/adr-3624/)).
