---
title: "A field tech commissions the device it places (#2687)"
date: 2026-12-02
refs: [2687]
---

The seeded `deploy` role (integrator or field tech) could place a device in its location but not
attach the endpoint that makes it collect. It now carries `endpoint:create,update`, and a location
grant reaches the endpoints on the components placed under it for read and create, the reach a
location grant already had for the components themselves, so a location-scoped operator's attach
works too
([ADR-2687](/architecture/decisions/#adr-2687-a-location-grant-attaches-the-endpoints-of-the-components-placed-in-it)).
The endpoint list reads through the component tier's read filter, so it lists what the component
list admits. Editing an endpoint keeps the component tier. Tests:
`TestADeployLocationGrantCommissionsTheDevicesPlacedInIt` (tech-east attaches, lists and opens the
endpoints of the devices placed in its location over real Postgres; a self location grant still
reaches none) and the cross-tier cases in `internal/scope`.
