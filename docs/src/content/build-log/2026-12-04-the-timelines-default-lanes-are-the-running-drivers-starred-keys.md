---
title: "The Timeline's default lanes are the running drivers' starred keys (#3161)"
date: 2026-12-04
refs: [3161, 3069]
---

A component's Timeline opens its Properties and Metrics lanes on the keys its running drivers star
(the drivers its endpoints were attached with, in endpoint order, then each driver's star order,
each key once), limited to the keys the component holds. A pick in the address still wins and `-`
still empties a lane. One pure function joins the stars (`web/src/lib/driver_stars.ts`), replacing
the empty placeholder #3061 left; a role without `driver:read` reads no catalog and starts empty.
