---
title: "An Overview sums up, and what a component is linked to has its own tab"
date: 2026-12-25
status: "Accepted"
summary: "An Overview only sums up. What a person filters, sorts, looks into or changes is on another tab. So every component has a Relationships tab with what waits for approval, its relationships, its dependencies and its unmatched records, and its rules are on Configure. A component that manages others shows counts on its Overview, and each count opens its list."
refs: [4036, 3624, 3097, 3889]
---

- **Date:** 2026-12-25 | **Status:** Accepted | **Pages:** [explore your fleet](/user-guide/basics/fleet/#relationships), [relationships](/concepts/fleet/relationships/#the-relationship-cards), [approvals](/admin-guide/approvals/), [rules](/admin-guide/automation/rules/#bindings-and-overrides-in-the-console)
- **Context:** a platform's Overview opened on a table of waiting links, and every component's Overview ended with
  its dependencies, its rules and its relationships. How the component is doing was hard to find among them.
- **Decision:** (#4036)
  1. **An Overview sums up.** When something needs real configuration, a look into the details, or filtering and
     sorting, it is on a different tab.
  2. **Every component has a Relationships tab,** whether or not it manages anything, so no page has to work out
     what a managing component is. Its order is what waits for approval, relationships, dependencies, unmatched
     records, and it draws only the parts with something in them.
  3. **The tab counts what waits,** so a person sees it from any tab.
  4. **The Overview of a component that manages others has counts,** and each one opens its list.
  5. **Event and calc rules are on Configure,** where the rest of the setup is.
  6. **A tab's lists are read when it opens.** The page reads only what its counts need.
  7. **A relationship card is headed by its verb,** from this page's side, on a component and on a system: Managed
     by, Scheduled by, Manages, Schedules. No column repeats it.
- **Rejected:** the tab only on components that report on others, since a page would then have a card or a tab of
  one name by a rule nobody can see. The waiting links inside the relationships card on the Overview, since
  approving is a job of its own.
- **Amends:** [ADR-3097](/developer/architecture/decisions/adr-3097/), where a component and a system have the same
  four tabs: a component has a fifth.
