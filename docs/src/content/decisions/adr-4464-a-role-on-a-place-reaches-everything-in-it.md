---
title: "A role on a place reaches everything in it"
date: 2026-12-30
status: Accepted
summary: "A role on a location does what it says to everything there and below. A role on a system does the same to its own components, one step and no further. Amended by #4588: it no longer reaches the systems inside it. A component in more than one system is deleted or moved only by someone who may do that on every one of them. Replaces the list of special cases in ADR-1498, ADR-2687, ADR-3873 and ADR-4076"
refs: [4464, 10, 1498, 2687, 3873, 4076, 4446]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [roles and grants](/admin-guide/access/roles/), [entities](/user-guide/fleet-setup/entities/), [variables](/admin-guide/values/variables/), [production](/deployment/production/#upgrades-and-rollback)
- **Context:** a role on a location could read and create the systems and components there, but not change them.
  Then endpoints were let in for some actions, and simulations for others. Each was right alone. Together they were
  a list nobody could keep in mind, and an Operator at one location could not acknowledge an alarm there.
- **Decision:**
  1. **On a location**, a role does what it says to everything there and in the locations below: systems, components,
     and all they own.
  2. **On a system**, it does the same to the system and the components in it, wherever they are placed. It is one
     step: not those components' other systems. It reaches the systems inside that one, as it did before, but not
     the components of those. (**Amended by #4588:** it no longer reaches the systems inside.)
  3. **A component in more than one system** is deleted or moved only by someone who may do that on all of them.
     This holds when it moves along with a system or a location too. Any one of them is enough to edit it, command
     it, or take it out of your own system. The refusal names no system.
  4. **Joining a system is a change of access**, so every membership counts in the check
     [ADR-4446](/developer/architecture/decisions/adr-4446/) makes: nobody gains a right over a component by adding
     it to a system, filling a slot with it or creating it there.
  5. **A move needs the right at both ends.** The new location has to be inside the mover's own right to move.
  6. **What a role may do does not change.** An admin-only secret still takes the admin tier.
- **How it is kept:** the server works out what a place reaches from the tier each resource sits on, and there is no
  list of exceptions to add to. A test tries every permission a route asks for, inside the place and outside it.
- **Rejected:** one more entry in the list for each case: that is how it became hard to follow. A chain, where a
  role on a system reaches the other systems its components are in: adding one shared device would open a whole other
  system. Any one system being enough to delete a shared component: one team could take away what another depends on.
- **Breaking:** a role on a location or a system reaches more than it did, secrets included. Deleting or moving a
  shared component takes more than it did. A system or a component inside another, with a location of its own, goes
  by that location alone, where a role on the outer one's location used to reach it.
- **Amended (#4588):** a role on an outer system no longer reaches the systems inside it ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
