---
title: "Who may break a simulation follows the components a grant covers"
date: 2026-12-26
status: Accepted
summary: "A person breaks and drives the simulation of the components their role covers and no other. One grant must carry both the action and the reach, for reads and for changes. Simulation resolves on the component tier, a subtree location grant reaches it for read and update, and a change is also checked on the component whose simulation answers."
refs: [4076, 4089, 10, 142, 1498, 1647, 2461, 3633, 3873]
---

- **Date:** 2026-12-26 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#who-may-break-a-simulation), [simulation](/concepts/collection/simulation/), [simulation guide](/user-guide/platform/simulation/#who-can-break-it)
- **Decision** (the architect, 2026-12-26):
  1. **The reach.** A person whose operator role covers a component may break its simulation (`PUT /components/{name}/impairment`) and drive it (`POST /components/{name}/simulation:fire`). They may do so to no other component.
  2. **One grant carries both.** `simulation:read` or `simulation:update` counts only over what that same grant covers. This holds for a component's routes, for `GET /outposts/{name}/simulation` and for `GET /simulation`.
  3. **The shape.** `simulation` is no longer a fleet-wide resource. It resolves on the component tier, as an endpoint does, and `crossTierLocation` admits it for `read` and `update`, so a subtree location grant reaches the simulations of the components placed under it.
  4. **Another component answers.** When a component is given the address of another one's simulation (#2461), the change lands on that other one, so it is checked there too. The refusal says that another component answers, and not which. An impairment set through the first is now stored on the one that answers, where before it was stored on the first and broke nothing. The check runs one way: whoever covers the one that answers may break it, and every component given its address goes with it.
  5. **A service with no endpoint** (#3633) asks for what is broken on it by name. It is now matched to the component of that name its own account holds a grant on, not to any component of that name, so breaking a component in one location cannot break a service of the same name in another.
  6. **Totals take the whole fleet.** An outpost's endpoint observation, and Platform health's simulation section, count every component, so they need `component:read` and `simulation:read` over the whole fleet.
  7. **A limit on driving.** More people may now send operations to a simulator they share, so `simulation:fire` takes the limit an on-demand poll has: two in flight per person and sixteen in all, then a 429, with nothing sent or audited.
- **Context:** Changing a simulation took `simulation:update` over the whole fleet, so an operator of one location saw the controls and was refused (#4076). Reading one took the action from any grant and the reach from any other, so two narrow grants added up to more than either gave (#4089). No shipped role reads more or less than before, since each one that reads simulations also reads components in the same grant. A custom role that reads components and not simulations now sees no simulated components in an outpost's list.
- **Not chosen:**
  - **Whole fleet only, with the controls hidden.** It keeps the operator of one location from testing their own site's monitoring, which is what the simulator is for.
  - **Taking the reach from `component:update`.** A location grant does not carry an edit to the components placed in it (#10), so an operator of one location would still be refused. Breaking a simulation edits nothing about the component. Running an endpoint's poll follows the same line ([ADR-3873](/developer/architecture/decisions/adr-3873/)).
  - **Reaching through a system.** A system grant reaches none of the components in its slots, for any resource. Its operator cannot open them, so they cannot break them. This follows when that reach is built (#10).
  - **Adding or removing a simulated component or system.** Those keep the checks they had: they create and delete real rows, and the ruling covers breaking and driving only.
