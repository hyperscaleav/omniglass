---
title: "System templates retire into standards (#3291)"
date: 2026-12-05
refs: [3291, 3287]
---

The `system_template` kind leaves the catalog: the loader refuses it as an unknown kind, the lab's
`mr55-system` and `ds55-system` are gone, and `GET /templates?kind=system_template` lists nothing (the
value stays accepted for released clients). `POST /systems:createFromTemplate`, released in v0.1.0,
stays for a deprecation period as an alias marked deprecated with `x-replaced-by`, answering from
`POST /systems:createFromStandard`: it builds to the standard named, else to its `template` read as a
standard's name; `mr55-system` and `ds55-system` answer with the standard, system type and slot products
they carried, and any other name that is no standard is a 404 naming the replacement. The console's
New system offers **From a standard** instead of **From a template**: choose a standard you hold, read
which components its pinned slots bring, and create the system with them. The build's dry-run now
holds every pinned product to a type its slot accepts, since a pin is what a system created from the
standard is staffed with. The `start-from-template` walkthrough becomes `start-a-system-from-a-standard`
(ADR-3287).
