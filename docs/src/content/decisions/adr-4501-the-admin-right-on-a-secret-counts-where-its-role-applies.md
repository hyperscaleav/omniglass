---
title: "The admin right on a secret counts where its role applies"
date: 2026-12-30
status: "Accepted"
summary: "An admin-sensitive secret needs the admin right from a grant that reaches the secret's owner. A platform secret, or one from the environment, needs a grant over everything. Where the right does not apply the secret stays hidden. Extends ADR-0025"
refs: [4501]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#grants-role-times-scope), [variables](/concepts/values/variables/#secret-an-encrypted-cascaded-value), [collection](/concepts/collection/), [secrets](/admin-guide/values/secrets/)
- **Context:** a secret can be marked admin-sensitive
  ([ADR-0025](/developer/architecture/decisions/adr-0025/)), and a role is held at a place. This says how the two
  meet for a person with different roles in different places.
- **Decision:** the admin right on a secret counts where the role that gives it applies.
  1. **It is a set of places, not a yes or no.** The API works out where each action is held at the admin tier, the
     same way it does for the action itself, and hands both to the Storage Gateway.
  2. **One rule for every use:** list, a component's effective secrets, create, update, delete, reveal, copy, and
     binding one to an endpoint, a planned or simulated system, a notification target or the mail relay.
  3. **A platform secret, or one from the environment, needs a grant over everything.**
  4. **Where the right does not apply the secret is hidden:** left out of lists and effective secrets, and a 404 by
     name or id. The filter is part of the list's one query.
- **Rejected:** showing a one-location admin the masked row of a platform secret their devices use. It would make the
  effective view the one place where the rule differs. A check in each route: a new route could forget it.
- **Breaking:** in a component's effective secrets, an admin of one location sees the admin-sensitive secrets
  owned there and below it. To see one owned above, or by the platform, give them a grant that reaches its owner.
