---
title: "A read-only viewer is offered the entity form as Details (#2471)"
date: 2026-12-02
refs: [2471, 2423]
---

Since #2423 the blade renders the detail page's body, and the one form lives on the Configure tab, which only a
caller with `<kind>:update` or `<kind>:delete` was offered, so a viewer lost an entity's label, classification
and tags in the blade. Every reader is now offered the tab: Configure with update or delete, **Details** (same
key, so `?tab=configure` still lands) without, read-only with no Edit and no Delete. The choice is
`configureTab` in `web/src/lib/tabstate.ts`, used by the component, system and location details; the server
answers the same reads it did.
