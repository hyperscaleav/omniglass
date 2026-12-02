---
title: "The simulated video bar's sign-in names each place once (#2843)"
date: 2026-12-02
refs: [2843]
---

The simulated video bar signed in as `room-{site}-{building}-{room}@shinra.lan`, but a corporate
place's building and room names already carry their parents (`hq`, `hq-tower`, `hq-tower-4-01`),
so the account read `room-hq-hq-tower-hq-tower-4-01@shinra.lan`. The template is now
`room-{room}@shinra.lan`, which reads `room-hq-tower-4-01@shinra.lan`: the room's own name, once,
and still unique per place. Test: `TestSigninNamesEachPlaceOnce`.
