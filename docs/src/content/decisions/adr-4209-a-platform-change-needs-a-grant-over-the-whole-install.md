---
title: "A platform change needs a grant over the whole install"
date: 2026-12-28
status: "Accepted"
summary: "`platform:create`, `platform:update` and `platform:delete` count only from a grant that covers everything. One check decides it for every platform change. Reads keep the reach they had. Amends ADR-0057"
refs: [4209]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#install-wide-authority-is-not-fleet-scope), [platform settings](/admin-guide/values/settings/), [settings](/concepts/values/settings/), [cascade](/concepts/values/cascade/), [tags](/concepts/values/tags/), [variables](/admin-guide/values/variables/), [secrets](/admin-guide/values/secrets/), [outposts](/user-guide/collection/outposts/)
- **Context:** a grant says what a person may do and where. [ADR-0057](/developer/architecture/decisions/adr-0057/)
  gave a change to the whole install its own permission, `platform:<action>`, and did not say how far the grant
  that carries it must reach. A platform value reaches every location, so the grant must too.
- **Decision:** (#4209, the architect's ruling) a change to the whole install needs a grant that covers the whole
  install.
  1. **The right and the reach come from one grant.** `platform:create`, `platform:update` and `platform:delete`
     count only from a grant over everything whose role holds them. Two grants do not add up to one.
  2. **One place decides.** `canPlatform` in the API answers it for every platform change, whether the platform
     right is the route's own permission or its second one. A test reads the routes from the generated spec, so a
     new route is held to the rule with no list to keep. (Since
     [ADR-4229](/developer/architecture/decisions/adr-4229/) the check sits in `allows`, which every route gate
     calls. `canPlatform` asks the same question for a handler's second permission.)
  3. **The resource permission is checked as before,** beside the platform right.
  4. **Reads do not change.** Each platform read keeps the reach it had.
  5. **The refusal says why:** a 403 that names the permission and the grant it must come from.
  6. **The console asks the same question,** and offers a platform change only to people who may make it.
- **Rejected:** a scope check in the Storage Gateway for each kind of platform row. Each new kind would have to
  remember its own. Refusing a grant of `admin` or `owner` at a location: the role is useful there for everything
  that is not install-wide.
- **Breaking:** a platform change needs a grant over the whole install. Give the people who look after the whole
  install a grant over everything.
