---
title: "Component templates retire into products (#3295)"
date: 2026-12-05
refs: [3295, 3287]
---

The `component_template` kind leaves the catalog with a hard cut, with the lab's five: a product
carries its driver and defaults, and shared settings come from variables and secrets. `POST
/components:createFromTemplate` and its CLI command are removed, `component_template` is no longer a kind
`GET /templates` accepts, the console's New component offers no template, and the Catalog's Components
group loses its Templates slot. A component is created from its product by `POST /components`
(ADR-3287).
