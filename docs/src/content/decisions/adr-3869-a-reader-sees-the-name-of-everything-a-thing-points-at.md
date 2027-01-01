---
title: "A reader sees the name of everything a thing points at"
date: 2026-12-22
status: Accepted
summary: "Whoever can read a component or a system sees the name and label of everything its fields point at (its systems, its location, its parent) and of everything that touched it (what caused its alarm, reported its values, sent its command or holds its endpoint). Where they cannot open that thing, the name is plain text: no id, no link and nothing else of it. One name-only reference carries it on every read, and the guard knows it by its shape. Supersedes decisions 1, 2 and 5 of ADR-3633."
refs: [3869, 3633, 3040, 3803]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [core entities](/concepts/fleet/core-entities/), [commands](/concepts/telemetry/commands/), [the fleet](/user-guide/basics/fleet/#a-component)
- **Decision:** (#3869) One rule replaces the list of cases in decisions 1, 2 and 5 of
  [ADR-3633](/developer/architecture/decisions/adr-3633/).
  1. **The rule.** If you can read a component or a system, you see the name and label of everything its
     fields point at, and of everything that touched it. Where you cannot open that thing, you see
     nothing else of it: no id, health, location, tag, address or time.
  2. **What its fields point at.** A component's systems (the primary one on its own body, and every one in
     `GET /components/{name}/memberships`), its location and its parent. A system's location and its parent.
  3. **What touched it.** The component whose alarm caused one of its alarms (`root_alarm`), each component
     its values came through (`managed_by`, `scheduled_by`), the component that sent its command (`via`),
     and the upstream component that holds its endpoint (an `upstream` gate reason on the reachability read).
  4. **One reference.** A name-only reference is a name and a label with no id. It is spelled `{name, label}`
     where the field is an object, and as the field and its label side by side (`location` and
     `location_label`) where the field was a name already. The id field is absent, and an absent id is how a
     client knows to draw plain text. A row the reader can open has the same two words and its id, so no
     field that shipped in a release changes its meaning. `location_withheld` stays: it is true when the location is one
     the reader cannot open.
  5. **Never read, not dropped later.** The memberships read picks each system's id in the query, by the
     reader's own `system:read`, and selects nothing else of a system. A command read picks what belongs to
     the component that sent it (its id, endpoint, outpost, driver and answer) the same way, by
     `component:read`. What a root alarm says is read by a second query, for the roots the reader can open
     and no others. Only an id the row itself holds (a component's location, an alarm's cause) is read first:
     the API needs it to check the reader's scope, and leaves it out of the answer.
  6. **The guard knows the shape.** `TestNoReadNamesARowItsReaderCannotOpen` lets a hidden row be named by a
     name-only reference under any key, and fails on an id or any other field of that row beside it. No
     field is exempt by its key any more, save the address fields
     [ADR-3040.2](/developer/architecture/decisions/adr-3040-2/) left open.
     `TestTheGuardStillSeesALeakInsideANameOnlyReference` proves the guard still fails.
- **Context:** the architect, 2026-12-22: "When you don't have access to something, but it links to one of the
  core fields of a component or system, we need to be able to see the name of the thing that exists, but
  not view details about it." A person who could read a component but not its system saw "Hidden from you"
  on its page, so they could not say what the component was part of. ADR-3633 had already named the cause
  of an alarm and the service behind a value, one case at a time.
- **What stays as it was.** A system's member list and its slots still leave out a member the reader cannot
  read. So do search, and a list of relationships
  ([ADR-3633](/developer/architecture/decisions/adr-3633/) decision 4). **Amended (#4165):** a list of relationships names
  what feeds the component through a connection, [ADR-4165](/developer/architecture/decisions/adr-4165/). A location's own parent is named only
  where the reader can open it, since the rule is about components and systems. **Amended (#3888):**
  Explore names every location above whatever the reader can open, a location included
  ([ADR-3888](/developer/architecture/decisions/adr-3888/)). **Amended (#4472):** member lists, slots and relationship
  lists name what the reader cannot open ([ADR-4472](/developer/architecture/decisions/adr-4472/)); search still
  leaves it out.
- **Cost accepted:** the name and label of a system or a location now show to anyone who can read a
  component in it, so a sensitive name would show too.
- **Not chosen:** a nested object under a new key for each field (`location_ref`). It would say the same
  thing under two names, and a client would have to look in both.
- **Amended (#4588):** a system has no parent, so there is none to name. The systems it is a member of are named as its other references are ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
