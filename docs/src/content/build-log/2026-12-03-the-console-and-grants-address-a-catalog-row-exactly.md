---
title: "The console and grants address a catalog row exactly (#1434)"
date: 2026-12-03
refs: [1434, 318]
---

The rest of slice 4 of namespaced catalog keys (#318,
[ADR-0318](/architecture/decisions/#adr-0318-every-catalog-key-is-a-namespace-and-a-key)), finishing
the rollup that moved every catalog route to `{namespace}/{key}`.

The console prints a catalog row's identifier as its address, `og/x` or `local/x`, in every catalog
list and on every catalog blade (`CatalogKey`, and `IdentityCell` for any row that carries a
namespace). A list opens a row by that address, so a shipped `og` row that an operator's `local` row
shadows opens as itself, and a link naming only the bare key reads it along the search path, local
before og (`findCatalogRow`, which `FlatList` takes as `rowFind`). A contract line reaches the catalog
row it binds by uuid, and the contract caches are keyed by the classifier's namespace and key.

A grant names its role exactly: a bare role name both `local` and `og` hold is a 409 naming both rows
and their uuids, on a user grant and a group grant alike, where part one answered 422. The escalation
guard now measures a role named by its uuid as that exact row; it had flattened a uuid through an
index keyed by name, to the empty set, so any uuid passed the cover check.

Tests: `TestAGrantNamingABareRoleBothNamespacesHoldIsAConflictNamingBoth` and
`TestAGrantNamingARoleByUUIDIsHeldToTheGrantersCover` (`internal/api`); `catalog_key.test.ts`, the
Metrics page's two-namespace cases and the contract editor's shadowed-line case (`web`).
