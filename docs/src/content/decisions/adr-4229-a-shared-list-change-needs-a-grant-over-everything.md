---
title: "A shared list change needs a grant over everything"
date: 2026-12-28
status: "Accepted"
summary: "A change to a list every location uses (vendors, products, drivers, standards, types, tag keys, rules, severity levels) counts only from a grant over everything. The route gate decides it from the permission. The console hides what a person may not use. Extends ADR-4209"
refs: [4229, 4209]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#a-shared-list-belongs-to-every-location), [catalog overview](/admin-guide/catalog/#who-may-change-a-list), [API design](/developer/architecture/api/), [entities](/user-guide/fleet-setup/entities/)
- **Context:** every location reads one set of lists. A new name on a standard shows on every system built to it.
  Rules, severity levels and tag keys took a grant over everything to change. The other lists did not say how far
  the grant must reach.
- **Decision:** (#4229, the architect's ruling) a change to a shared list needs that list's own permission from a
  grant over everything.
  1. **No new permission.** The list keeps its own (`vendor:update`). An operator over everything edits the types
     their role names, as before, and no role changes.
  2. **One check, at the route gate.** `allows` in the API answers it for every gate from the permission's name,
     for a platform change ([ADR-4209](/developer/architecture/decisions/adr-4209/)) and a list change alike. The
     lists come from the table that gives each catalog its address, so a new catalog is held to the rule from its
     first route. A test reads the routes from the generated spec.
  3. **A route with two permissions checks the one that applies.** Binding a rule to a product or a standard is a
     list change. Binding it to one component or system is that row's own change, by the reach of the grant.
  4. **Building from a list is not a change to it.** Creating a system, a component or an endpoint writes no list.
  5. **The Storage Gateway keeps its own refusal** for rules, severity levels and tag keys, fed the same scope. It
     is the second line, not a second rule.
  6. **The console hides New, Edit and Delete** from someone who may not use them, on every catalog page. It used to
     grey the pair and name the permission. The server's list of shared lists is generated into the console.
- **Rejected:** asking for `platform:<action>`: operators over everything would lose the types they edit today. A
  call in each handler: a new route could forget it.
- **Breaking:** an admin, owner or operator of one location no longer changes a shared list. Give the people who
  look after the lists a grant over everything.
