---
title: "A create may fill the slots of the system it makes"
date: 2026-12-28
status: "Accepted"
summary: "Someone who may create a system and its components at a place may fill that system's slots in the same create, with no update permission. So Deploy at one location is enough to create a whole system there, unless its standard declares connections (ADR-3809). Everything the create reaches that was there before it keeps its own check. Amends ADR-3287"
refs: [4147, 3287, 3306, 10]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#what-a-create-needs-to-reach), [roles](/admin-guide/access/roles/)
- **Context:** a system created with its components is many writes in one. [ADR-3287](/developer/architecture/decisions/adr-3287/)
  ran each as if it stood alone, so filling a slot asked for `system:update` and `component:update`, as
  assigning a component to a system that exists does. A grant at a location carries create and read to what
  is placed there, and not update (#10). So Deploy at a location could create the system, and create each
  component, but not both in one go.
- **Decision:** (#4147, the architect's ruling) if a person may create the system and its components at that
  place, filling the slots in that same create is allowed too. Nobody gains the right to change anything
  that already exists.
  1. **The update permissions are not asked over the rows a create makes:** the slot each new component fills
     in the new system, and the values both start with. In the write, each is allowed on that one row by its
     id, only until the create ends.
  2. **What was there before the create keeps its own check:** a parent system, a location, a secret, an
     outpost, a simulated address, a system a component joins, and what a matching component can link. A slot
     of a create takes a product and never an existing component, as before.
  3. **The check and the write still read one list.** The two updates stay on it, as permissions over
     something the create reaches, not something it makes.
  4. **A single create and a batch answer the same.** A row of a batch may sit under a system an earlier row
     makes, since that one is the create's own too.
  5. **Adding a simulated system does not change.** It has its own list of permissions, and still asks for both
     updates.
- **Rejected:** letting a location grant carry update to what is placed there. That gives everyone who holds
  one the right to change what exists, which is a larger question (#10). Dropping the scope check in the write
  and trusting the check before it: the write must refuse on its own. Asking for update held anywhere, with no
  reach: it would refuse a role that may only create, for a permission the create does not use.
- **Amended ([ADR-4464](/developer/architecture/decisions/adr-4464/)):** a role on a location now does carry
  `update` to what is placed there. The rest stands: a create still asks for no update over the rows it makes, so a
  role that may only create can use it.
- **Narrowed ([ADR-3809](/developer/architecture/decisions/adr-3809/)):** a create that makes the connections a
  standard declares also takes `component:update` and `command:issue` on both ends of each.
- **Amended (#4588):** a system has no parent, so a create checks no parent system. A system it is made inside takes `system:update` on that system, and a batch row may be made inside a system an earlier row makes ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
