---
title: "A location's health names only the systems its reader can open (#2487)"
date: 2026-12-02
refs: [2487]
---

A `self` location grant reads the location and reaches no system placed in it, yet its holder's
`GET /locations/{name}/health` named every system beneath the location while the system list was
empty and each named system was a 404. The drill-down is now read under the caller's `system:read`,
injected into the query by the gateway's read filter, so it names exactly the systems the caller can
list and open, whatever grant shape admitted the location. The verdict stays the location's own,
folded over every system beneath it, the health its recorded transitions trace
([ADR-2487](/architecture/decisions/#adr-2487-a-locations-health-drill-down-names-only-the-systems-its-reader-can-open)).
Test: `TestALocationHealthNamesOnlyTheSystemsItsReaderLists` drives four grant shapes (a self
location grant, the same with one system grant, a subtree location grant, the under-only deploy
grant) over real Postgres and holds each one's drill-down equal to its system list.
