---
title: "A location grant attaches the endpoints of the components placed in it"
date: 2026-12-02
status: "Superseded by [ADR-4464](/developer/architecture/decisions/adr-4464/)"
summary: "The seeded deploy role carries endpoint:create,update, and a subtree location grant reaches the endpoints on the components placed under it for read and create, the reach ADR-1498 gave the components themselves, so a field tech can commission the device it creates there. Editing, retrying and deleting an endpoint stay on the component tier (#10); running one moved with the location grant in ADR-3873."
refs: [2687, 1498, 10, 961]
---

- **Date:** 2026-12-02 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [Access](/admin-guide/access/roles/)
- **Decision:**
  1. **The role.** `deploy` (integrator or field tech) carries `endpoint:create,update`, beside its create, update, rename and move on the three tree tiers. Not `retry` or `run` (operating a running endpoint is the operator's; ADR-3873 later added `run` so the tech can test the device they add), and not `delete` (the role deletes nothing). Seeded roles are boot-seed data (`internal/seed/roles.yaml`, upserted on every start), so an install picks the grant up on its next start with no migration.
  2. **The reach.** `crossTierLocation` admits `endpoint` beside `system` and `component` for `read` and `create`: a subtree location grant's root lands in `Set.LocationIDs` for an endpoint scope, and the gateway matches it against the endpoint's owning component's placement through the component tier's read filter, as it matches the component. The endpoint list now reads through that filter (`newReadFilter`), so it admits what the component list admits.
- **Context:** The synthetic user's field tech (#961, tech-east: deploy at a location, under only) placed a device and could not attach the endpoint that makes it collect (#2687). The role's documented purpose is building out the locations beneath its own, and a device that never collects is not built out, so the permission belongs in the role. The permission alone would have changed nothing for that grant shape: an endpoint resolves on the component tier, and a location grant reached the components placed under it but not what hangs off them, so a location-scoped operator, which always held `endpoint:create`, was refused the same attach. Shipping the permission without the reach would ship a capability that acts on nothing in the shape the role is granted in, the reason `alarm:acknowledge` stays off `deploy`.
- **Not chosen:**
  - **The permission alone.** Inert at a location, as above; it would have helped only a component-scoped deploy grant.
  - **Every resource that hangs off a component.** Tasks, alarms, commands and notifications keep their own tier: commissioning needs the endpoint, and widening the others (acknowledging, commanding) is the rest of #10, not this.
  - **Editing through the location grant.** The modify actions stay on their own tier for the endpoint as for the component (#10), so the tech edits an endpoint it attached only with a component-scoped grant.
- **Amended by [ADR-3873](/developer/architecture/decisions/adr-3873/):** the deploy role also carries `endpoint:run`, and a location grant reaches endpoint run as it reaches read and create (#3873).
- **Superseded by [ADR-4464](/developer/architecture/decisions/adr-4464/):** an endpoint follows the one rule, for every action.
