---
title: "A connection a switch proposes is an item in Approvals"
date: 2026-12-30
status: Accepted
summary: "What a switch's own tables say is plugged into its ports is pending in Approvals beside the links a driver's match proposes, with its port and its evidence, and is approved or rejected by the same routes. Deciding one takes update and command on both ends, and on both ends of a connection it ends. Someone who cannot see both ends is told nothing. The proposal routes and the words accept and dismiss are gone, and every pending and decided proposal is carried over."
refs: [4167, 2875, 3634, 3752, 3889, 4036, 4165]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [approvals](/admin-guide/approvals/), [core entities](/concepts/fleet/core-entities/#proposed-connections-discovery-proposes-an-operator-decides), [relationships](/concepts/fleet/relationships/#the-relationships-tab), [explore your fleet](/user-guide/basics/fleet/#relationships), [identity and access](/concepts/access/identity-access/#who-decides-a-link)
- **Context:** [ADR-2875](/developer/architecture/decisions/adr-2875/) gave what a switch finds a list, routes and words of
  its own: accept and dismiss. [Approvals](/admin-guide/approvals/) came later, for the links a driver's match proposes. So
  a person had two places to look, and two ways to say yes.
- **Decision:**
  1. **One list.** A connection a switch proposes is an item of the kind `proposed_connection`. Its subject is the
     port, its upstream is the switch, and its one choice is the component. It carries the entries in the switch's tables
     that say so, and it is approved or rejected with every other item, many at once.
  2. **The rights of making it by hand.** Approving or rejecting takes `component:update` and `command:issue` on both ends
     ([ADR-3889](/developer/architecture/decisions/adr-3889/)). Turning one down used to take update on one end alone.
  3. **A move says what it ends.** When the same two components already have a connection for the same thing, approving
     ends that one and makes the new one in one transaction. The rights are checked on both ends of each connection that ends
     too. The item names what it would end. If that changes after a person read it, the decision is refused, and they read
     the list again.
  4. **An end you cannot see is not told.** The item shows to someone who reads both ends and may update at least one.
     To anyone else a decision on it says it is gone or outside what they can see, whether it is pending, decided or never
     was. No count hints at it either.
  5. **Two components on a port with one device.** The switch may see one device give two names. Both components are
     proposed, since the tables cannot say which is right, and each item names the other when the reader may see it.
  6. **Nothing decided is lost.** The table becomes `connection_proposal`, keyed by the two ends, the port and the kind. A
     migration moves every row with its times and who decided it, so what was dismissed before is not proposed again.
- **Not chosen:**
  - Keeping the old routes for a release. There is no production install, and they would keep a second set of words.
  - Calling it a move when a component shows up on another switch. A device can have a link to two switches, so it gets a
    second connection, and a person ends the old one.
  - Ending what another component has on the port. The camera may be gone from port 2, or it may sit behind the same small
    switch as the panel now seen there. The tables cannot always say, so a person ends the old one.
- **Amends:** [ADR-2875](/developer/architecture/decisions/adr-2875/) decisions 3 and 5.
