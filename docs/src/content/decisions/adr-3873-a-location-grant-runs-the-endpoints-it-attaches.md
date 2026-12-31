---
title: "A location grant runs the endpoints it attaches"
date: 2026-12-22
status: "Superseded by [ADR-4464](/developer/architecture/decisions/adr-4464/)"
summary: "The seeded deploy role carries endpoint:run, and a subtree location grant reaches endpoint run on the components placed under it, the same reach ADR-2687 gave endpoint read and create. A field tech can test the device they just added. Update, retry and delete on an endpoint stay on the component tier (#10)."
refs: [3873, 2687, 1498, 3881, 10]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [Access](/admin-guide/access/roles/)
- **Decision:**
  1. **The role.** `deploy` carries `endpoint:create,update,run`. Run is what the test step of Add a component does: it runs each of the new endpoint's polls once and shows what came back.
  2. **The reach.** `crossTierLocation` admits `endpoint` for `run` beside `read` and `create`, so a subtree location grant's root lands in `Set.LocationIDs` for an endpoint run, matched by the owning component's placement. A location-scoped `operator`, which always held `endpoint:run`, gains the same reach there.
- **Context:** Adding a component saves it and then tests it (ADR-3881), so the test step always runs a poll. A Deploy user could add a device but not test it (#3873). The permission alone would have done nothing at a location, for the same reason ADR-2687 gave: an endpoint resolves on the component tier, and a location grant reached only the actions `crossTierLocation` admits. Running a poll points the outpost at the device's address, which creating the endpoint already allowed.
- **Not chosen:**
  - **Deploy only.** Admitting run for the deploy role alone would need a role-specific rule in scope resolution, which nothing else has. The architect kept the operator's widened reach (2026-12-22).
  - **Retry with run.** Retrying an endpoint's rejected session operates a running endpoint and stays the operator's, on the component tier.
- **Superseded by [ADR-4464](/developer/architecture/decisions/adr-4464/):** an endpoint follows the one rule, for every action.
