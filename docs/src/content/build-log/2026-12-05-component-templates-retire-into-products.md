---
title: "Component templates retire into products (#3295)"
date: 2026-12-05
refs: [3295, 3287]
---

The `component_template` kind leaves the catalog, with the lab's five: a product already carries its
driver and defaults, and shared settings come from variables and secrets. `POST
/components:createFromTemplate`, released in v0.1.0, stays for a deprecation period as an alias marked
deprecated with `x-replaced-by: POST /components`: it creates a component of the product named as its
`template`, attached through the product's driver when its inputs carry an address, and a name that is
no product is a 404 naming the replacement. `GET /templates?kind=component_template` lists nothing. The
console's New component offers no template, and the Catalog's Components group loses its Templates
slot. The dry-run's preset and declared-value checks go with the kind (ADR-3287).
