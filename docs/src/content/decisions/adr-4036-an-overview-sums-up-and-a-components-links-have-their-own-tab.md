---
title: "An Overview sums up, and what a component is linked to has its own tab"
date: 2026-12-25
status: "Accepted"
summary: "An Overview only sums up. What a person filters, looks into or changes is on another tab. So every component and every system has a Relationships tab. It is one list, drawn as a tree like Explore's: what is pending, the records matched to nothing, then each system with its components folded under it. One Status column says pending, unmatched, or how the thing is doing. An Overview shows counts, and each count opens the tab with the filter that leaves just those rows."
refs: [4036, 3624, 3097, 3889, 3752]
---

- **Date:** 2026-12-25 | **Status:** Accepted | **Pages:** [explore your fleet](/user-guide/basics/fleet/#relationships), [relationships](/concepts/fleet/relationships/#the-relationships-tab), [core entities](/concepts/fleet/core-entities/#dependency-edges-what-a-component-needs-apart-from-where-it-sits), [approvals](/admin-guide/approvals/), [rules](/admin-guide/automation/rules/#bindings-and-overrides-in-the-console)
- **Context:** a platform's Overview opened on a table of links to approve, and every component's Overview ended
  with its dependencies, its rules and its relationships. How the component is doing was hard to find among them.
- **Decision:** (#4036)
  1. **An Overview sums up.** Anything that needs setup, a look into the details, or a filter is on another tab.
  2. **Every component and every system has a Relationships tab,** whether or not it manages anything, so no page
     has to work out what a managing component is.
  3. **The tab is one list.** A link that is there, a link someone has to approve and a record that matches nothing
     are all rows in it. One Status column says which: **pending**, **unmatched**, or the health of the thing.
  4. **The list is a tree, like Explore's.** What is pending comes first, then the unmatched records, then each
     system with its linked components folded under it. A folded system says how many of them are pending or not
     healthy. The two trees share their keys, their folding arrow and their row and header look. Each keeps its
     own columns.
  5. **It filters by chips,** as Explore does: status, kind, relationship, location and record. It does not sort.
  6. **The Overview of a component that manages others has counts.** A count opens the tab with its chips set, and
     it is always the number of rows that opens.
  7. **The word is pending, everywhere:** the console, the API, the CLI and the docs. The old words are retired.
  8. **A dependency is a relationship,** so it is a row in the same list. A row's side panel has what you can do
     to it: approve or reject, end, remove, or say what a record is. Storage and the API still have two reads
     until connections are built (#3752); the console joins them. The word dependency stays where it explains
     what caused an alarm.
  9. **A record shows once.** A pending one the reader can see is not listed or counted as unmatched too. The
     API's list of unmatched records does not change.
  10. **Health comes in one read.** The fleet view now says the health of a component in no system too, so the list
      never asks for one thing's health at a time. A health the reader may not see is left blank, and **unknown**
      is only for a health nobody knows yet.
  11. **Event and calc rules are on Configure,** where the rest of the setup is.
- **Tried and dropped:** a card for each part, stacked (pending, relationships, unmatched), and a card for each verb.
  Then one flat table, and the same table with a heading per state: at 40 links, a system and its components sat far apart.
- **Rejected:** the tab only on components that report on others, since a page would then have a tab by a rule
  nobody can see. The links to approve on the Overview, since approving is a job of its own.
- **Amends:** [ADR-3097](/developer/architecture/decisions/adr-3097/), where a component and a system have the same
  four tabs: both now have a fifth, Relationships.
