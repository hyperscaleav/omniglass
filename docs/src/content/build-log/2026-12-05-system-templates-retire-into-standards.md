---
title: "System templates retire into standards (#3291)"
date: 2026-12-05
refs: [3291, 3287]
---

The `system_template` kind leaves the catalog with a hard cut: the loader refuses it, the lab's
`mr55-system` and `ds55-system` are gone, `POST /systems:createFromTemplate` and its CLI command are
removed, and `system_template` is no longer a kind `GET /templates` accepts. The console's New system
offers **From a standard**: choose a standard you hold, walk its slots choosing a product for each (a slot
pinning one product comes chosen) or leaving it empty, and create the system with them through `POST
/systems` given slots. The `start-from-template` walkthrough becomes `start-a-system-from-a-standard`.
The build's dry run holds every pinned product to a type its slot accepts (ADR-3287).
